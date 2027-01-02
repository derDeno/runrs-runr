//go:build linux || darwin

package host

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/derDeno/runrs-runr/internal/buildinfo"
	"github.com/derDeno/runrs-runr/internal/diagnostics"
	"golang.org/x/sys/unix"
)

type agentConnection struct {
	Controller     string `json:"controller"`
	CAFile         string `json:"ca_file"`
	EnrollmentFile string `json:"enrollment_file"`
}

func (c *agentConnection) validate(path string) error {
	base, err := url.Parse(c.Controller)
	if err != nil || base.Scheme != "https" || base.User != nil || base.Hostname() == "" ||
		(base.Path != "" && base.Path != "/") || base.RawQuery != "" || base.Fragment != "" {
		return errors.New("controller must be an HTTPS origin")
	}
	if c.CAFile == "" {
		return errors.New("CA file is required")
	}
	for _, reference := range []*string{&c.CAFile, &c.EnrollmentFile} {
		if *reference != "" && !filepath.IsAbs(*reference) {
			*reference = filepath.Join(filepath.Dir(path), *reference)
		}
	}
	return nil
}

type agentEngine interface {
	engine
	localCaches
	report(context.Context, map[string]Profile) (Resources, error)
}

func runAgent(ctx context.Context, config agentConnection, data string, profiles map[string]Profile, parallel int, updater *agentUpdater,
	makeEngine func(host, data string) agentEngine) error {
	if err := os.MkdirAll(data, 0700); err != nil {
		return err
	}
	data, err := filepath.Abs(data)
	if err != nil {
		return err
	}
	data, err = filepath.EvalSymlinks(data)
	if err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(data, "agent.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return errors.New("agent state is already in use")
	}
	if updater != nil {
		if err := updater.recoverTrial(); err != nil {
			return err
		}
	}
	log, daily, err := diagnostics.Open(data, "agent")
	if err != nil {
		return err
	}
	defer daily.Close()
	keyPath, certPath := filepath.Join(data, "host.key"), filepath.Join(data, "host.crt")
	key, err := localKey(keyPath)
	if err != nil {
		return err
	}
	ca, err := roots(config.CAFile)
	if err != nil {
		return err
	}
	client := hostClient{url: strings.TrimRight(config.Controller, "/"), ca: ca}
	cert, err := os.ReadFile(certPath)
	if errors.Is(err, os.ErrNotExist) {
		cert, err = client.register(ctx, config.EnrollmentFile, key, log)
		if err == nil {
			// Verify that the returned certificate belongs to the locally held key.
			if _, err = tls.X509KeyPair(cert, key); err == nil {
				err = atomicWrite(certPath, cert)
			}
		}
	}
	if err != nil {
		return err
	}
	transport, pair, err := client.authenticated(cert, key)
	if err != nil {
		return err
	}
	defer func() { transport.CloseIdleConnections() }()
	if !identifier.MatchString(pair.Leaf.Subject.CommonName) {
		return errors.New("invalid enrolled host name")
	}
	hostName := pair.Leaf.Subject.CommonName
	backend := makeEngine(hostName, data)
	exec, err := openExecutor(ctx, filepath.Join(data, "tasks.db"), backend, profiles)
	if err != nil {
		return err
	}
	defer exec.db.Close()
	exec.parallel = parallel
	var lastMaintenance time.Time
	var rules *CacheRules
	log.Info("host agent connected", "host", hostName, "protocol", Version, "build", buildinfo.Current())
	for ctx.Err() == nil {
		if time.Until(pair.Leaf.NotAfter) <= renewBefore {
			var renewal identity
			_, err = client.post(ctx, transport, "/v1/renew", struct{}{}, &renewal)
			if err == nil {
				var nextClient *http.Client
				var nextPair tls.Certificate
				nextClient, nextPair, err = client.authenticated([]byte(renewal.Certificate), key)
				if err == nil && nextPair.Leaf.Subject.CommonName != hostName {
					err = errors.New("renewal returned a different host identity")
				}
				if err == nil {
					err = atomicWrite(certPath, []byte(renewal.Certificate))
				}
				if err == nil {
					transport.CloseIdleConnections()
					transport, pair = nextClient, nextPair
				}
			}
		} else {
			err = nil
		}
		handled := false
		if err == nil {
			cycle, cancel := context.WithTimeout(ctx, 20*time.Second)
			handled, err = runCycle(cycle, client, transport, backend, exec, &lastMaintenance, &rules, log, updater)
			cancel()
		}
		if updater != nil && updater.trial != "" && err != nil {
			// Let systemd or launchd restart the previously confirmed agent.
			return fmt.Errorf("updated agent could not confirm startup: %w", err)
		}
		if updater != nil && updater.next != nil {
			update := updater.next
			updater.next = nil
			log.Info("installing agent release", "tag", update.Tag)
			installErr := updater.install(ctx, *update)
			updater.report = UpdateReport{ID: update.ID, Failed: true}
			log.Error("agent update failed", "error", installErr)
		}
		if err != nil && ctx.Err() == nil {
			log.Warn("host agent will retry", "error", err)
		}
		// A v2 poll carries one command. Acknowledge it promptly when
		// other runners may also have commands waiting.
		delay := 3 * time.Second
		if handled && err == nil && parallel > 1 {
			delay = 250 * time.Millisecond
		}
		if !pause(ctx, delay) {
			break
		}
	}
	return nil
}

func runCycle(ctx context.Context, client hostClient, transport *http.Client, backend agentEngine, exec *executor,
	lastMaintenance *time.Time, rules **CacheRules, log *slog.Logger, updater *agentUpdater) (bool, error) {
	snapshot, err := backend.report(ctx, exec.profiles)
	if err != nil {
		return false, err
	}
	data := snapshot.WorkRoot
	disk := snapshot.DockerRoot
	if disk == "" {
		disk = data
	}
	var floor uint64
	for name, profile := range exec.profiles {
		if profile.NeedsStorage() {
			want := profile.MinFreeBytes
			if *rules != nil {
				want += (*rules).Host.DiskReserve + (*rules).Profiles[name].DiskReserve
			}
			floor = max(floor, want)
		}
	}
	pressure := func() bool {
		free, err := freeAt(data)
		return err == nil && free < floor
	}
	if floor > 0 && (time.Since(*lastMaintenance) >= time.Minute || pressure()) {
		maintenance, cancel := context.WithTimeout(ctx, 4*time.Second)
		count, sweepErr := exec.sweepCaches(maintenance, backend, time.Now(), *rules, pressure)
		cancel()
		if sweepErr != nil {
			log.Warn("idle cache maintenance incomplete", "error", sweepErr)
		}
		if count > 0 {
			log.Info("idle caches reclaimed", "namespaces", count)
			snapshot, err = backend.report(ctx, exec.profiles)
			if err != nil {
				return false, err
			}
		}
		*lastMaintenance = time.Now()
	}
	snapshot.Parallel = exec.parallel
	statuses, err := exec.statuses(ctx)
	if err != nil {
		return false, err
	}
	if err := exec.observe(ctx, statuses); err != nil {
		return false, err
	}
	statuses, err = exec.statuses(ctx)
	if err != nil {
		return false, err
	}
	if native, ok := backend.(interface{ workspaceReady([]Status) bool }); ok && !native.workspaceReady(statuses) {
		snapshot.Profiles = nil
		snapshot.ToolchainError = nativeCleanupPending
	}
	var response Reply
	report := Poll{Version: Version, Resources: snapshot, Statuses: statuses,
		Inventory: &Inventory{Agent: buildinfo.Current(), Runners: snapshot.runnerBuilds, UniversalLinux: snapshot.OS == "linux", CacheSupported: snapshot.OS == "linux", CacheFallback: snapshot.cacheFallback}}
	for _, p := range exec.profiles {
		if p.PlaywrightCache != "" {
			report.Inventory.CacheOrigin = p.PlaywrightCache
			break
		}
	}
	if updater != nil {
		report.Inventory.Update = &updater.report
	}
	_, pollErr := client.post(ctx, transport, "/v2/poll", report, &response)
	if err := errors.Join(pollErr, exec.cleanup(ctx, statuses)); err != nil {
		return false, err
	}
	if response.Version != Version {
		return false, errors.New("unsupported controller protocol version")
	}
	if updater != nil && updater.trial != "" {
		if err := updater.confirm(); err != nil {
			return false, err
		}
	}
	if response.Update != nil {
		if updater == nil || response.Assignment != nil || !report.Idle() {
			return false, errors.New("agent update not allowed")
		}
		updater.next = response.Update
		return true, nil
	}
	if response.Cache != nil && (*rules == nil || response.Cache.Host != (*rules).Host ||
		!maps.Equal(response.Cache.Profiles, (*rules).Profiles)) {
		*rules = response.Cache
		*lastMaintenance = time.Time{}
	}
	if response.Assignment != nil {
		if !report.permits(*response.Assignment) {
			return false, errors.New("host cannot accept a new runner")
		}
		current, err := backend.report(ctx, exec.profiles)
		if err != nil {
			return false, err
		}
		return true, exec.accept(ctx, *response.Assignment, current, disk)
	}
	return false, nil
}

func freeAt(path string) (uint64, error) {
	var stat unix.Statfs_t
	if err := unix.Statfs(path, &stat); err != nil {
		return 0, err
	}
	return uint64(stat.Bavail) * uint64(stat.Bsize), nil
}

type hostClient struct {
	url string
	ca  *x509.CertPool
}

func (c hostClient) register(ctx context.Context, codePath string, key []byte, log *slog.Logger) ([]byte, error) {
	code, err := os.ReadFile(codePath)
	if err != nil {
		return nil, fmt.Errorf("read enrollment code: %w", err)
	}
	csr, err := createCSR(key)
	if err != nil {
		return nil, err
	}
	parsed, err := x509.ParseCertificateRequest(csr)
	if err != nil {
		return nil, err
	}
	reported := false
	client := c.httpClient(nil)
	defer client.CloseIdleConnections()
	for {
		var response identity
		status, err := c.post(ctx, client, "/v1/enroll", enrollment{strings.TrimSpace(string(code)), csr}, &response)
		if err != nil {
			return nil, err
		}
		if status == http.StatusOK && response.Certificate != "" {
			return []byte(response.Certificate), nil
		}
		if status != http.StatusAccepted {
			return nil, errors.New("unexpected enrollment response")
		}
		if !reported {
			log.Info("host key ready for approval", "host", response.Name, "key_sha256", keyFingerprint(parsed.RawSubjectPublicKeyInfo))
			reported = true
		}
		if !pause(ctx, 3*time.Second) {
			return nil, ctx.Err()
		}
	}
}

func (c hostClient) authenticated(cert, key []byte) (*http.Client, tls.Certificate, error) {
	pair, err := tls.X509KeyPair(cert, key)
	if err != nil {
		return nil, pair, err
	}
	return c.httpClient([]tls.Certificate{pair}), pair, nil
}

func (c hostClient) httpClient(certs []tls.Certificate) *http.Client {
	return &http.Client{
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{TLSClientConfig: &tls.Config{
			RootCAs: c.ca, MinVersion: tls.VersionTLS13, Certificates: certs,
		}},
	}
}

func (c hostClient) post(ctx context.Context, client *http.Client, path string, body, response any) (int, error) {
	var inventory string
	if poll, ok := body.(Poll); ok && poll.Inventory != nil {
		data, err := json.Marshal(poll.Inventory)
		if err != nil {
			return 0, err
		}
		if base64.RawStdEncoding.EncodedLen(len(data)) <= inventoryHeaderLimit {
			inventory = base64.RawStdEncoding.EncodeToString(data)
		}
		poll.Inventory = nil
		body = poll
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url+path, bytes.NewReader(raw))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	if inventory != "" {
		req.Header.Set(inventoryHeader, inventory)
	}
	res, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusAccepted {
		return res.StatusCode, fmt.Errorf("host controller returned %s for %s", res.Status, path)
	}
	return res.StatusCode, json.NewDecoder(io.LimitReader(res.Body, 128<<10)).Decode(response)
}

func pause(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func localKey(path string) ([]byte, error) {
	key, err := os.ReadFile(path)
	if !errors.Is(err, os.ErrNotExist) {
		return key, err
	}
	key, err = newKey()
	if err != nil {
		return nil, err
	}
	return key, atomicWrite(path, key)
}

func atomicWrite(path string, value []byte) error {
	directory := filepath.Dir(path)
	file, err := os.CreateTemp(directory, ".identity-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err := file.Write(value); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Rename(file.Name(), path); err != nil {
		return err
	}
	dir, err := os.Open(directory)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

var cacheName = regexp.MustCompile(`^i[1-9][0-9]*-[a-z0-9-]+-[a-z0-9]+-[a-f0-9]{16}$`)

func removeChild(base, name string) error {
	if !(identifier.MatchString(name) || cacheName.MatchString(name)) {
		return errors.New("invalid cleanup target")
	}
	resolved, err := filepath.EvalSymlinks(base)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || resolved != base || !filepath.IsAbs(base) {
		return errors.New("cleanup parent has an unexpected location")
	}
	root, err := os.OpenRoot(base)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	return root.RemoveAll(name)
}
