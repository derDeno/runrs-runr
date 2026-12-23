package main

import (
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/derDeno/runrs-runr/internal/admin"
	"github.com/derDeno/runrs-runr/internal/control"
	"github.com/derDeno/runrs-runr/internal/github"
	"github.com/derDeno/runrs-runr/internal/host"
	"github.com/derDeno/runrs-runr/internal/scheduler"
	"github.com/derDeno/runrs-runr/internal/sqlite"
	"github.com/derDeno/runrs-runr/internal/state"
)

const setupWindow = 15 * time.Minute
const setupCodeFile = ".setup-code"

var setupSchema = "CREATE TABLE managed_config (id INTEGER PRIMARY KEY CHECK(id=1), body BLOB NOT NULL)"

type managedApp struct {
	github.ManagedApp
	Slug string
}

type managedHost struct {
	Platform      string
	Profiles      []string
	TrustedDocker bool
	Accounts      map[int64]string
}

type managedConfig struct {
	Salt, Password                          []byte
	CACert, CAKey                           []byte
	AdminOrigin, AgentOrigin, WebhookOrigin string
	Apps                                    []managedApp
	Groups                                  map[int64]string
	Hosts                                   map[string]managedHost
	Profiles                                map[string]scheduler.Profile
	Parallel                                int
}

func defaultConfig() managedConfig {
	return managedConfig{
		Parallel: 1,
		Hosts:    make(map[string]managedHost),
		Groups:   make(map[int64]string),
		Profiles: map[string]scheduler.Profile{
			"linux":   {Parallel: 1, CPUs: 1, MemoryBytes: 1 << 30, MinFreeBytes: 4 << 30},
			"general": {Parallel: 1, CPUs: 2, MemoryBytes: 3 << 30, MinFreeBytes: 8 << 30},
			"android": {Parallel: 1, CPUs: 2, MemoryBytes: 4 << 30, MinFreeBytes: 12 << 30},
			"macos":   {Parallel: 1, CPUs: 2, MemoryBytes: 6 << 30, MinFreeBytes: 20 << 30},
		},
	}
}

func (cfg managedConfig) authenticate(username, password string) bool {
	digest, err := pbkdf2.Key(sha256.New, password, cfg.Salt, 600_000, 32)
	return err == nil && subtle.ConstantTimeCompare(digest, cfg.Password) == 1 && username == "admin"
}

func (cfg managedConfig) runtimeSettings() (github.Settings, scheduler.Config, error) {
	labels := make(map[string]string)
	for name := range cfg.Profiles {
		labels[name] = "rr-" + name
	}
	var apps []github.ManagedApp
	pilot := scheduler.Config{
		Hosts:           make(map[string][]string),
		Profiles:        cfg.Profiles,
		ParallelPerHost: cfg.Parallel,
	}
	for name, h := range cfg.Hosts {
		pilot.Hosts[name] = h.Profiles
	}
	for _, app := range cfg.Apps {
		apps = append(apps, app.ManagedApp)
		for _, install := range app.Installations {
			pilot.Installations = append(pilot.Installations, install.ID)
		}
	}
	settings, err := github.ManagedSettings(labels, apps)
	return settings, pilot, err
}

type managedRuntime struct {
	runtime
	agents   http.Handler
	agentTLS *tls.Config
}

type managedServer struct {
	ctx      context.Context
	data     string
	db       *sql.DB
	log      *slog.Logger
	registry *host.Registry
	policy   *control.Store
	access   *admin.Access

	mu       sync.RWMutex
	config   managedConfig
	revision int
	active   atomic.Pointer[managedRuntime]
	deadline time.Time
	codeHash [32]byte

	manifestMu sync.Mutex
	manifests  map[string]manifestRequest
}

func runManaged(ctx context.Context, address, data string, log *slog.Logger) error {
	lock, err := state.LockController(data)
	if err != nil {
		return err
	}
	defer lock.Close()
	// Pre-create the private SQLite file with explicit permissions, including on bind mounts.
	path := filepath.Join(data, "setup.db")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err == nil {
		if err := file.Close(); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrExist) {
		return err
	}
	if err := os.Chmod(path, 0600); err != nil {
		return err
	}
	db, err := sqlite.Open(ctx, path, setupSchema)
	if err != nil {
		return err
	}
	defer db.Close()
	registry, err := host.OpenRegistry(ctx, filepath.Join(data, "hosts.db"))
	if err != nil {
		return err
	}
	defer registry.Close()
	policy, err := control.Open(ctx, filepath.Join(data, "control.db"))
	if err != nil {
		return err
	}
	defer policy.Close()
	server := &managedServer{ctx: ctx, data: data, db: db, log: log, registry: registry,
		policy: policy, access: admin.NewAccess(), manifests: make(map[string]manifestRequest)}
	var raw []byte
	err = db.QueryRowContext(ctx, "SELECT body FROM managed_config WHERE id=1").Scan(&raw)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		code := rand.Text()
		server.codeHash = sha256.Sum256([]byte(code))
		if err := writeSetupCode(data, code); err != nil {
			return err
		}
		server.deadline = time.Now().Add(setupWindow)
		expire := time.AfterFunc(setupWindow, func() {
			server.mu.Lock()
			defer server.mu.Unlock()
			if server.active.Load() == nil {
				server.codeHash = [32]byte{}
				_ = os.Remove(filepath.Join(data, setupCodeFile))
			}
		})
		defer expire.Stop()
		log.Info("initial setup available", "expires", server.deadline.UTC().Format(time.RFC3339))
	case err == nil:
		if err := json.Unmarshal(raw, &server.config); err != nil {
			return err
		}
		active, err := server.open(server.config)
		if err != nil {
			return err
		}
		server.active.Store(active)
		active.start()
		_ = os.Remove(filepath.Join(data, setupCodeFile))
	default:
		return err
	}
	defer func() {
		if active := server.active.Load(); active != nil {
			active.close()
		}
	}()
	tlsConfig := &tls.Config{
		MinVersion: tls.VersionTLS13,
		GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) {
			active := server.active.Load()
			if active == nil || active.agentTLS == nil {
				return nil, errors.New("agent endpoint is not configured")
			}
			return active.agentTLS, nil
		},
	}
	return serve(ctx, log, map[string]endpoint{
		address: {
			handler:      server,
			writeTimeout: 75 * time.Second,
			listen:       func(l net.Listener) net.Listener { return sharePort(l, tlsConfig) },
		},
	})
}

func writeSetupCode(data, code string) error {
	file, err := os.CreateTemp(data, ".setup-code-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.WriteString(code + "\n")
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), filepath.Join(data, setupCodeFile))
}

func (m *managedServer) open(cfg managedConfig) (*managedRuntime, error) {
	settings, pilot, err := cfg.runtimeSettings()
	if err != nil {
		return nil, err
	}
	authority, err := host.ManagedAuthority(cfg.CACert, cfg.CAKey)
	if err != nil {
		return nil, err
	}
	relay := host.NewController(m.registry, authority)
	active, err := openRuntime(m.ctx, m.data, settings, pilot, m.registry, relay, admin.Options{
		Origin: cfg.AdminOrigin, Logger: m.log, Managed: true, Access: m.access,
		Authenticate: cfg.authenticate, Configure: http.HandlerFunc(m.configure),
	})
	if err != nil {
		return nil, err
	}
	managed := &managedRuntime{runtime: active, agents: relay.Handler()}
	if cfg.AgentOrigin != "" {
		origin, _ := url.Parse(cfg.AgentOrigin)
		managed.agentTLS = authority.ServerTLS(origin.Hostname())
	}
	return managed, nil
}

// apply runs with m.mu held. Changes wait for assignments to drain before replacing
// clients and host relay state, and the previous configuration remains loadable on failure.
func (m *managedServer) apply(ctx context.Context, next managedConfig, action string) error {
	if err := m.mayConfigure(ctx); err != nil {
		return err
	}
	previous := m.active.Load()
	if previous == nil || previous.hasActive == nil {
		if err := m.policy.Change(ctx, control.Audit{Actor: "admin", Action: action}, func(s *control.Settings) error {
			s.StartsPaused = true
			return nil
		}); err != nil {
			return err
		}
	}
	raw, err := json.Marshal(next)
	if err != nil {
		return err
	}
	candidate, err := m.open(next)
	if err != nil {
		return err
	}
	if previous != nil {
		previous.stop()
		if previous.hasActive != nil {
			inFlight, err := previous.hasActive(ctx)
			if err != nil || inFlight {
				candidate.close()
				previous.start()
				if err != nil {
					return err
				}
				return errors.New("wait for the pending assignment to finish cleanup")
			}
		}
	}
	if _, err := m.db.ExecContext(ctx, "INSERT INTO managed_config (id, body) VALUES (1, ?) ON CONFLICT(id) DO UPDATE SET body=excluded.body", raw); err != nil {
		candidate.close()
		if previous != nil {
			previous.start()
		}
		return err
	}
	if previous != nil {
		previous.close()
	}
	m.config = next
	m.revision++
	m.active.Store(candidate)
	candidate.start()
	return nil
}

func (m *managedServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Configuration has its own write lock and shares administrator sessions with
	// the active runtime. Normal requests hold the read lock for their duration.
	if r.TLS == nil && r.URL.Path == "/admin/configuration" {
		if active := m.active.Load(); active != nil {
			active.admin.ServeHTTP(w, r)
			return
		}
	}
	m.mu.RLock()
	active := m.active.Load()
	if active == nil {
		m.mu.RUnlock()
		m.bootstrap(w, r)
		return
	}
	defer m.mu.RUnlock()
	switch {
	case r.TLS != nil:
		active.agents.ServeHTTP(w, r)
	case strings.HasPrefix(r.URL.Path, "/webhooks/github/"):
		active.webhooks.ServeHTTP(w, r)
	case r.URL.Path == "/setup":
		http.Redirect(w, r, "/admin/configuration", http.StatusSeeOther)
	default:
		active.admin.ServeHTTP(w, r)
	}
}

func (m *managedServer) copyConfig(revision int) (managedConfig, error) {
	var next managedConfig
	if revision != m.revision {
		return next, errors.New("configuration changed; reload this page and try again")
	}
	raw, err := json.Marshal(m.config)
	if err == nil {
		err = json.Unmarshal(raw, &next)
	}
	return next, err
}

func (m *managedServer) mayConfigure(ctx context.Context) error {
	previous := m.active.Load()
	if previous != nil && previous.hasActive != nil {
		policy, err := m.policy.Read(ctx)
		if err != nil {
			return err
		}
		if !policy.StartsPaused {
			return errors.New("pause new starts in Administration before changing this configuration")
		}
		active, err := previous.hasActive(ctx)
		if err != nil {
			return err
		}
		if active {
			return errors.New("wait for current assignments to finish and clean up")
		}
	}
	return nil
}
