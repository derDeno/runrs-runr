package main

import (
	"cmp"
	"context"
	"crypto/pbkdf2"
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
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/derDeno/runrs-runr/internal/admin"
	"github.com/derDeno/runrs-runr/internal/control"
	"github.com/derDeno/runrs-runr/internal/github"
	"github.com/derDeno/runrs-runr/internal/host"
	"github.com/derDeno/runrs-runr/internal/pool"
	"github.com/derDeno/runrs-runr/internal/provider"
	"github.com/derDeno/runrs-runr/internal/provider/libvirt"
	"github.com/derDeno/runrs-runr/internal/scheduler"
	"github.com/derDeno/runrs-runr/internal/sqlite"
	"github.com/derDeno/runrs-runr/internal/state"
	"github.com/derDeno/runrs-runr/internal/webui"
)

const setupWindow = 15 * time.Minute

var setupSchema = "CREATE TABLE managed_config (id INTEGER PRIMARY KEY CHECK(id=1), body BLOB NOT NULL)"

type managedApp struct {
	github.ManagedApp
	Slug string
}

type managedHost struct {
	Platform     string
	Profiles     []string
	Parallel     int // Zero inherits the Linux default.
	ProfileSlots map[string]int
	Accounts     map[int64]string
}

func (h managedHost) runnerSlots(defaultSlots int) int {
	if h.Platform == "darwin-arm64" {
		return 1
	}
	return cmp.Or(h.Parallel, defaultSlots)
}

func (h managedHost) profileSlots(name string, defaultSlots int) int {
	return min(h.runnerSlots(defaultSlots), max(1, h.ProfileSlots[name]))
}

type managedConfig struct {
	Maintenance                             map[string]bool        `json:",omitempty"`
	NodeLimits                              *nodeLimits            `json:",omitempty"`
	Updates                                 map[string]poolUpdate  `json:",omitempty"`
	Monitoring                              *monitorLimits         `json:",omitempty"`
	ClusterBudgets                          map[string]pool.Budget `json:",omitempty"`
	Providers                               map[string]vmProvider  `json:",omitempty"`
	InfraRevision                           int
	Pools                                   pool.Catalog `json:",omitempty"`
	CacheOrigin                             string
	CachePreferred                          bool
	CacheHosts                              map[string]string
	CachePools                              map[string]string `json:",omitempty"`
	CachePins                               map[string]string
	Salt, Password                          []byte
	CACert, CAKey                           []byte
	AdminOrigin, AgentOrigin, WebhookOrigin string
	ShareAdminOrigin                        bool
	Apps                                    []managedApp
	Groups                                  map[int64]string
	Hosts                                   map[string]managedHost
	Profiles                                map[string]scheduler.Profile
	Parallel                                int
}

func defaultConfig() managedConfig {
	return managedConfig{
		ShareAdminOrigin: true,
		Parallel:         1,
		Hosts:            make(map[string]managedHost),
		Groups:           make(map[int64]string),
		Profiles: map[string]scheduler.Profile{
			"linux":        {Parallel: 1, CPUs: 1, MemoryBytes: 1 << 30, MinFreeBytes: 4 << 30},
			"linux-setup":  {Parallel: 1, CPUs: 2, MemoryBytes: 3 << 30, MinFreeBytes: 8 << 30},
			"linux-docker": {Parallel: 1, CPUs: 2, MemoryBytes: 3 << 30, MinFreeBytes: 8 << 30},
			"general":      {Parallel: 1, CPUs: 2, MemoryBytes: 3 << 30, MinFreeBytes: 8 << 30},
			"android":      {Parallel: 1, CPUs: 2, MemoryBytes: 4 << 30, MinFreeBytes: 12 << 30},
			"macos":        {Parallel: 1, CPUs: 2, MemoryBytes: 6 << 30, MinFreeBytes: 20 << 30},
		},
	}
}

// Add missing budgets without selecting profiles for existing hosts or
// overwriting limits chosen by the operator.
func loadManagedConfig(raw []byte) (managedConfig, error) {
	cfg := managedConfig{Profiles: defaultConfig().Profiles}
	err := json.Unmarshal(raw, &cfg)
	if err == nil {
		err = cfg.validatePools()
	}
	return cfg, err
}

func (cfg managedConfig) adminOrigin() string {
	if cfg.ShareAdminOrigin {
		return cfg.WebhookOrigin
	}
	return cfg.AdminOrigin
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
		MacInstallations: make(map[string][]int64),
		Hosts:            make(map[string][]string),
		Profiles:         cfg.Profiles,
		ParallelPerHost:  cfg.Parallel,
		HostSlots:        make(map[string]int),
		ProfileSlots:     make(map[string]map[string]int),
	}
	for name, h := range cfg.Hosts {
		if h.Platform == "darwin-arm64" {
			pilot.MacInstallations[name] = []int64{}
			for id, account := range h.Accounts {
				if account != "" {
					pilot.MacInstallations[name] = append(pilot.MacInstallations[name], id)
				}
			}
			slices.Sort(pilot.MacInstallations[name])
		}
		pilot.Hosts[name] = h.Profiles
		pilot.HostSlots[name] = h.runnerSlots(cfg.Parallel)
		pilot.ProfileSlots[name] = make(map[string]int)
		for _, profile := range h.Profiles {
			pilot.ProfileSlots[name][profile] = h.profileSlots(profile, cfg.Parallel)
		}
	}
	for name := range cfg.Pools {
		item, _ := cfg.Pools.Current(name)
		if item.ManagedVM() || item.Enabled && item.Budget != (pool.Budget{}) {
			labels["vm-"+name] = item.Label
			pilot.VMOnly = len(cfg.Hosts) == 0
		}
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
	clones       *pool.Clones
	agents       http.Handler
	agentTLS     *tls.Config
	publicOrigin *url.URL
}

type managedServer struct {
	samples  map[string]nodeSample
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

	recovery   map[string][]recoveryEntry
	retries    map[string]poolRetry
	review     *restoreReview
	vmMu       sync.Mutex
	vmIO       bool
	guests     map[string]*webGuest
	guestPort  guestListener
	scaling    map[string]bool
	kvmLoad    func(context.Context) (provider.NodeLoad, error)
	kvmCatalog func(context.Context, string) (provider.Catalog, error)
	kvmOpen    func(libvirt.Config) (localVM, error)
	manifestMu sync.Mutex
	manifests  map[string]manifestRequest
	installers sync.Map // One-time bearer token to pendingInstaller.
}

func runManaged(ctx context.Context, address, publicHTTPS, data string, log *slog.Logger) error {
	if publicHTTPS != "" && publicHTTPS == address {
		return errors.New("public HTTPS requires a separate listen address")
	}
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
	// Remove the obsolete code file when upgrading an existing deployment.
	_ = os.Remove(filepath.Join(data, ".setup-code"))
	var raw []byte
	err = db.QueryRowContext(ctx, "SELECT body FROM managed_config WHERE id=1").Scan(&raw)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		server.deadline = time.Now().Add(setupWindow)
		log.Info("initial setup available", "expires", server.deadline.UTC().Format(time.RFC3339))
	case err == nil:
		server.config, err = loadManagedConfig(raw)
		if err != nil {
			return err
		}
		for _, p := range server.config.Providers {
			for _, ref := range []string{p.SecretRef, p.ACLSecretRef} {
				if ref != "" {
					if _, err := state.ProviderSecret(data, ref); err != nil {
						log.Warn("provider secret unavailable, check RUNRS_PROVIDER_KEY_FILE and statectl migrate-secrets", "provider", p.Name)
						break
					}
				}
			}
		}
		active, err := server.open(server.config)
		if err != nil {
			return err
		}
		if err := registry.InvalidateGuests(ctx); err != nil {
			active.close()
			return err
		}
		server.beginRecovery()
		server.active.Store(active)
		active.start()
	default:
		return err
	}
	scaleCtx, stopScaling := context.WithCancel(ctx)
	finished := make(chan struct{})
	go func() { defer close(finished); server.runScaling(scaleCtx) }()
	defer func() {
		stopScaling()
		<-finished
		for _, g := range server.guests {
			g.cancel()
			<-g.done
		}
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
	routes := map[string]endpoint{
		address: {
			handler:      server,
			writeTimeout: 75 * time.Second,
			listen:       func(l net.Listener) net.Listener { return sharePort(l, tlsConfig) },
		},
	}
	if publicHTTPS != "" {
		routes[publicHTTPS] = server.publicHTTPSEndpoint()
	}
	return serve(ctx, log, routes)
}

func (m *managedServer) open(cfg managedConfig) (*managedRuntime, error) {
	clones := m.poolRuntime(cfg)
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
		Origin: cfg.adminOrigin(), Logger: m.log, Managed: true, Access: m.access,
		Authenticate: cfg.authenticate, Configure: http.HandlerFunc(m.configure),
		AgentUpgrade: m.issueAgentUpgrade,
	}, clones)
	if err != nil {
		return nil, err
	}
	managed := &managedRuntime{runtime: active, agents: relay.Handler(), clones: clones}
	if cfg.WebhookOrigin != "" {
		managed.publicOrigin, _ = url.Parse(cfg.WebhookOrigin)
	}
	if cfg.AgentOrigin != "" {
		origin, _ := url.Parse(cfg.AgentOrigin)
		managed.agentTLS = authority.ServerTLS(origin.Hostname())
	}
	return managed, nil
}

// apply runs with m.mu held. Changes wait for assignments to drain before replacing
// clients and host relay state, and the previous configuration remains loadable on failure.
func (m *managedServer) apply(ctx context.Context, next managedConfig, action string) error {
	for _, g := range m.guests {
		if !g.finished() {
			return errVMBusy
		}
	}
	if m.vmIO || len(m.scaling) > 0 {
		return errVMBusy
	}
	for name, history := range m.config.Pools {
		versions := next.Pools[name]
		if len(versions) < len(history) || !slices.EqualFunc(history, versions[:len(history)], pool.Config.Equal) {
			return errors.New("invalid VM pool configuration")
		}
	}
	if err := next.validatePools(); err != nil {
		return err
	}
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
	m.serveRequest(w, r, r.TLS != nil)
}

func (m *managedServer) serveRequest(w http.ResponseWriter, r *http.Request, agent bool) {
	// Configuration has its own write lock and shares administrator sessions with
	// the active runtime. Normal requests hold the read lock for their duration.
	// Streams stop when their runtime closes, without blocking configuration writes.
	if !agent && (r.URL.Path == "/api/admin/configuration" || r.URL.Path == "/api/admin/cache" || r.URL.Path == "/api/events") {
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
	case agent && r.URL.Path == "/install.sh":
		m.serveInstaller(w, r)
	case agent:
		active.agents.ServeHTTP(w, r)
	case strings.HasPrefix(r.URL.Path, "/webhooks/github/"):
		active.webhooks.ServeHTTP(w, r)
	case r.URL.Path == "/api/setup":
		webui.Navigate(w, "/login")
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
			return errors.New("turn off Scheduling in the top bar before changing this configuration")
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
