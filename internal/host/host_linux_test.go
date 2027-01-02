package host

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/derDeno/runrs-runr/internal/buildinfo"
)

func TestEnrollmentPollingRenewalAndRevocation(t *testing.T) {
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "hosts.db")
	registry, err := OpenRegistry(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer registry.Close()
	now := time.Now()
	authority, serverCert := testAuthority(t, now)
	controller := NewController(registry, authority)
	var policyRevision atomic.Int64
	controller.SetStartGate(func(_ context.Context, revision int64) bool { return revision == policyRevision.Load() })
	var clock atomic.Int64
	clock.Store(now.Add(-certificateLife + renewBefore/2).Unix())
	controller.now = func() time.Time { return time.Unix(clock.Load(), 0) }
	server := httptest.NewUnstartedServer(controller.Handler())
	server.TLS = authority.TLS(serverCert)
	server.StartTLS()
	defer server.Close()
	client := hostClient{url: server.URL, ca: authority.pool}
	bootstrap := client.httpClient(nil)
	defer bootstrap.CloseIdleConnections()

	code, err := registry.Invite(ctx, "test-linux")
	if err != nil {
		t.Fatal(err)
	}
	key, csr := testCSR(t)
	var response identity
	postStatus(t, client, bootstrap, "/v1/enroll", enrollment{code, csr}, &response, 202)
	if response.Certificate != "" {
		t.Fatal("received a certificate before operator approval")
	}
	postStatus(t, client, bootstrap, "/v2/poll", Poll{Version: Version}, &Reply{}, 403)
	_, otherCSR := testCSR(t)
	postStatus(t, client, bootstrap, "/v1/enroll", enrollment{code, otherCSR}, &response, 403)
	if err := registry.Approve(ctx, "test-linux", "wrong fingerprint"); err == nil {
		t.Fatal("approved a different fingerprint")
	}
	parsed, err := x509.ParseCertificateRequest(csr)
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.Approve(ctx, "test-linux", keyFingerprint(parsed.RawSubjectPublicKeyInfo)); err != nil {
		t.Fatal(err)
	}
	postStatus(t, client, bootstrap, "/v1/enroll", enrollment{code, csr}, &response, 200)
	cert := response.Certificate
	postStatus(t, client, bootstrap, "/v1/enroll", enrollment{code, csr}, &response, 200)
	if response.Certificate != cert {
		t.Fatal("enrollment replay issued a new certificate")
	}
	original, pair, err := client.authenticated([]byte(cert), key)
	if err != nil {
		t.Fatal(err)
	}
	defer original.CloseIdleConnections()
	report := Poll{Version: Version, Resources: Resources{OS: "linux", Arch: "amd64", CPUs: 4}}
	reply := Reply{}
	postStatus(t, client, original, "/v2/poll", report, &reply, 200)
	report.Inventory = &Inventory{
		UniversalLinux: true,
		Agent:          buildinfo.Info{Version: "0.1.0-dev+g123456789abc"},
		Runners:        map[string]RunnerBuild{"general": {Image: "fixture/general:dev", GitHubRunner: "2.339.1"}},
	}
	postStatus(t, client, original, "/v2/poll", report, &reply, 200)
	hosts, err := registry.List(ctx)
	if err != nil || len(hosts) != 1 || hosts[0].Poll == nil || hosts[0].Poll.Inventory == nil {
		t.Fatalf("host inventory was not stored: %+v, %v", hosts, err)
	}
	inventory := hosts[0].Poll.Inventory
	if !inventory.UniversalLinux || inventory.Agent != report.Inventory.Agent || inventory.Runners["general"] != report.Inventory.Runners["general"] {
		t.Fatalf("unexpected stored inventory: %+v", inventory)
	}
	update := AgentUpdate{Tag: "v1.2.3", Digest: "sha256:" + strings.Repeat("a", 64)}
	if controller.QueueUpdate(hosts[0], update) == nil {
		t.Fatal("queued update for a legacy agent")
	}
	report.Inventory.Update = &UpdateReport{}
	postStatus(t, client, original, "/v2/poll", report, &reply, 200)
	hosts, err = registry.List(ctx)
	if err != nil || controller.QueueUpdate(hosts[0], update) != nil {
		t.Fatal("could not queue agent update")
	}
	report.Statuses = []Status{{ID: "busy", Profile: "general", Phase: Prepared}}
	postStatus(t, client, original, "/v2/poll", report, &reply, 200)
	if reply.Update != nil || controller.pollUpdate("test-linux", hosts[0].Generation+1, *hosts[0].Poll) != nil {
		t.Fatal("update delivered to a busy or re-enrolled host")
	}
	report.Statuses[0].Phase = Cleaned
	postStatus(t, client, original, "/v2/poll", report, &reply, 200)
	if reply.Update == nil || reply.Update.Tag != update.Tag || reply.Update.Digest != update.Digest || reply.Update.ID == "" {
		t.Fatalf("missing update: %+v", reply)
	}
	report.Inventory.Update.ID = reply.Update.ID
	reply = Reply{}
	postStatus(t, client, original, "/v2/poll", report, &reply, 200)
	hosts, err = registry.List(ctx)
	if err != nil || controller.UpdateStatus(hosts[0]) != "Agent updated" || reply.Update != nil {
		t.Fatal("expected a single delivery with a confirmed update")
	}
	report.Statuses = nil
	postStatus(t, client, bootstrap, "/v1/enroll", enrollment{code, csr}, &response, 403)

	command := Assignment{ID: "job-1", Profile: "general", JIT: base64.StdEncoding.EncodeToString([]byte("fictional jit input"))}
	if err := controller.Dispatch(ctx, "test-linux", command); err != nil {
		t.Fatal(err)
	}
	report.Statuses = []Status{{ID: "other", Profile: "general", Phase: Blocked}}
	reply = Reply{}
	postStatus(t, client, original, "/v2/poll", report, &reply, 200)
	if reply.Assignment != nil {
		t.Fatal("delivered queued JIT after host reported cleanup lock")
	}
	report.Statuses = nil
	postStatus(t, client, original, "/v2/poll", report, &reply, 200)
	if reply.Assignment != nil {
		t.Fatal("replayed stale JIT after cleanup")
	}
	if err := controller.Dispatch(ctx, "test-linux", command); err != nil {
		t.Fatal(err)
	}
	postStatus(t, client, original, "/v2/poll", report, &reply, 200)
	if reply.Assignment == nil || *reply.Assignment != command {
		t.Fatal("assignment was not delivered to the authenticated host")
	}
	report.Statuses = []Status{{ID: command.ID, Profile: command.Profile, Phase: Running}}
	reply = Reply{}
	postStatus(t, client, original, "/v2/poll", report, &reply, 200)
	if reply.Assignment != nil {
		t.Fatal("controller retained acknowledged JIT input")
	}
	database, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(database, []byte(command.JIT)) {
		t.Fatal("controller persisted JIT input")
	}

	nextCommand := command
	nextCommand.ID = "job-2"
	if err := controller.Dispatch(ctx, "test-linux", nextCommand); err != nil {
		t.Fatal(err)
	}
	clock.Store(now.Unix())
	postStatus(t, client, original, "/v1/renew", struct{}{}, &response, 200)
	renewal := response.Certificate
	postStatus(t, client, original, "/v1/renew", struct{}{}, &response, 200)
	if response.Certificate == cert || response.Certificate != renewal {
		t.Fatal("renewal retry did not return the same renewed certificate")
	}
	renewed, next, err := client.authenticated([]byte(renewal), key)
	if err != nil {
		t.Fatal(err)
	}
	defer renewed.CloseIdleConnections()
	if next.Leaf.SerialNumber.Cmp(pair.Leaf.SerialNumber) == 0 {
		t.Fatal("certificate was not rotated")
	}
	postStatus(t, client, original, "/v2/poll", report, &Reply{}, 403)
	reply = Reply{}
	postStatus(t, client, renewed, "/v2/poll", report, &reply, 200)
	if reply.Assignment == nil || reply.Assignment.ID != nextCommand.ID {
		t.Fatal("certificate renewal dropped a pending assignment")
	}
	nextCommand.PolicyRevision = 42
	if err := controller.Command(ctx, "test-linux", 1, nextCommand); err != nil {
		t.Fatal(err)
	}
	policyRevision.Store(43)
	reply = Reply{}
	postStatus(t, client, renewed, "/v2/poll", report, &reply, 200)
	if reply.Assignment != nil {
		t.Fatal("agent received a JIT configuration after the start policy changed")
	}
	renewed.CloseIdleConnections()
	postStatus(t, client, renewed, "/v2/poll", report, &Reply{}, 200)
	if err := registry.Revoke(ctx, "test-linux"); err != nil {
		t.Fatal(err)
	}
	postStatus(t, client, renewed, "/v2/poll", report, &Reply{}, 403)
	postStatus(t, client, renewed, "/v1/renew", struct{}{}, &identity{}, 403)
	expired, err := registry.Invite(ctx, "expired")
	if err != nil {
		t.Fatal(err)
	}
	clock.Store(now.Add(16 * time.Minute).Unix())
	postStatus(t, client, bootstrap, "/v1/enroll", enrollment{expired, csr}, &identity{}, 403)
}

func TestUpdateExpiresAndReportsFailures(t *testing.T) {
	now := time.Now()
	controller := NewController(nil, nil)
	controller.now = func() time.Time { return now }
	report := Poll{Version: Version, Resources: Resources{OS: "darwin", Arch: "arm64"}, Inventory: &Inventory{Update: &UpdateReport{}}}
	item := HostRecord{Name: "mac", Enrollment: "enrolled", Generation: 1, SeenAt: now, Poll: &report}
	update := AgentUpdate{Tag: "v1.2.3", Digest: "sha256:" + strings.Repeat("a", 64)}
	if err := controller.QueueUpdate(item, update); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	if controller.pollUpdate(item.Name, 1, report) != nil || controller.UpdateStatus(item) == UpdatePending {
		t.Fatal("expired command still pending or delivered")
	}
	if err := controller.QueueUpdate(item, update); err != nil {
		t.Fatal(err)
	}
	request := controller.pollUpdate(item.Name, 1, report)
	if request == nil || controller.pollUpdate(item.Name, 1, report) != nil {
		t.Fatal("expected exactly one delivery")
	}
	report.Inventory.Update = &UpdateReport{ID: request.ID, Failed: true}
	controller.pollUpdate(item.Name, 1, report)
	if !strings.Contains(controller.UpdateStatus(item), "failed") {
		t.Fatal("failure not reported")
	}
}

func TestLinuxAgentReportsProfileLimits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "host-agent.json")
	for _, tc := range []struct {
		total, general int
		valid          bool
	}{{2, 0, true}, {3, 2, true}, {64, 64, true}, {65, 1, false}, {2, 3, false}, {3, -1, false}} {
		cfg := agentConfig{
			agentConnection: agentConnection{Controller: "https://controller.test", CAFile: "ca.crt"},
			DockerSocket:    "/var/run/docker.sock",
			Parallel:        tc.total,
			Profiles: map[string]Profile{
				"general": {Image: "fixture:1", Parallel: tc.general, CPUs: 1, MemoryBytes: 64 << 20, MinFreeBytes: 1},
			},
		}
		raw, err := json.Marshal(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
		config, err := loadAgent(path)
		if (err == nil) != tc.valid {
			t.Fatalf("unexpected validation for %+v: %v", tc, err)
		}
		if err != nil {
			continue
		}
		res, err := resources(config.Profiles)
		res.Parallel = config.Parallel
		if err != nil || res.ProfileSlots["general"] != tc.general || !(Poll{Version: Version, Resources: res}).valid() {
			t.Fatalf("incorrect agent capacity for %+v: %+v %v", tc, res, err)
		}
	}
}

func TestOneAgentReceivesConcurrentRunnerStarts(t *testing.T) {
	ctx := t.Context()
	registry, err := OpenRegistry(ctx, filepath.Join(t.TempDir(), "hosts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer registry.Close()
	if _, err := registry.db.ExecContext(ctx, `INSERT INTO hosts(name,deadline,serial,last_seen) VALUES ('lab',0,'1',1)`); err != nil {
		t.Fatal(err)
	}
	controller := NewController(registry, nil)
	cert := &x509.Certificate{Subject: pkix.Name{CommonName: "lab"}, SerialNumber: big.NewInt(1)}
	report := Poll{Version: Version, Resources: Resources{
		OS: "linux", Arch: "amd64", CPUs: 4, Parallel: 3, Profiles: []string{"general", "android"}, ProfileSlots: map[string]int{"general": 2},
	}}
	for _, name := range []string{"general-1", "android", "general-2"} {
		profile, _, _ := strings.Cut(name, "-")
		id := "job-" + name
		report.Statuses = append(report.Statuses, Status{ID: id, Profile: profile, Phase: Prepared})
		start := Assignment{ID: id, Profile: profile, Action: Start, JIT: base64.StdEncoding.EncodeToString([]byte(id))}
		if err := controller.Command(ctx, "lab", 1, start); err != nil {
			t.Fatal(err)
		}
	}
	poll := func(want string) {
		t.Helper()
		body, err := json.Marshal(report)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("POST", "/v2/poll", bytes.NewReader(body))
		req.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{cert}, VerifiedChains: [][]*x509.Certificate{{cert}}}
		w := httptest.NewRecorder()
		controller.poll(w, req)
		var reply Reply
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &reply) != nil {
			t.Fatalf("poll failed: %d", w.Code)
		}
		if want == "" {
			if reply.Assignment != nil {
				t.Fatal("retained an acknowledged or canceled start")
			}
			return
		}
		a := reply.Assignment
		profile, _, _ := strings.Cut(want, "-")
		if a == nil || a.Profile != profile || a.ID != "job-"+want || a.JIT != base64.StdEncoding.EncodeToString([]byte(a.ID)) {
			t.Fatalf("expected the %s runner's own start command", want)
		}
	}
	poll("general-1")
	poll("android") // General has yet to acknowledge its start.
	poll("general-2")
	report.Statuses[0].Phase = Running
	poll("android")
	controller.Clear("lab", "job-general-2")
	poll("android")
	report.Statuses[1].Phase = Running
	poll("")
}

func TestRegistrationOnlyAnnouncesAcceptedKey(t *testing.T) {
	key, csr := testCSR(t)
	request, err := x509.ParseCertificateRequest(csr)
	if err != nil {
		t.Fatal(err)
	}
	code := filepath.Join(t.TempDir(), "enrollment.code")
	if err := os.WriteFile(code, []byte("example"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, status := range []int{http.StatusForbidden, http.StatusAccepted} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				send(w, status, identity{Name: "test-host"})
			}))
			defer server.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			var output bytes.Buffer
			// Stop polling as soon as the agent reports the fingerprint.
			log := slog.New(slog.NewJSONHandler(&output, &slog.HandlerOptions{
				ReplaceAttr: func(_ []string, attr slog.Attr) slog.Attr {
					if attr.Key == "key_sha256" {
						cancel()
					}
					return attr
				},
			}))
			_, err := (hostClient{url: server.URL}).register(ctx, code, key, log)
			if status == http.StatusForbidden {
				if err == nil || !strings.Contains(err.Error(), "403") || output.Len() != 0 {
					t.Fatalf("rejected registration: %v, %s", err, output.String())
				}
			} else if !errors.Is(err, context.Canceled) || !strings.Contains(output.String(), keyFingerprint(request.RawSubjectPublicKeyInfo)) {
				t.Fatalf("missing accepted fingerprint: %v, %s", err, output.String())
			}
		})
	}
}

func TestReinviteExpiredHost(t *testing.T) {
	ctx := t.Context()
	registry, err := OpenRegistry(ctx, filepath.Join(t.TempDir(), "hosts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer registry.Close()
	authority, _ := testAuthority(t, time.Now())
	controller := NewController(registry, authority)
	_, raw := testCSR(t)
	csr, err := x509.ParseCertificateRequest(raw)
	if err != nil {
		t.Fatal(err)
	}
	fingerprint := keyFingerprint(csr.RawSubjectPublicKeyInfo)
	check := func(state string, deadline bool) {
		t.Helper()
		items, err := registry.List(ctx)
		if err != nil || len(items) != 1 || items[0].Enrollment != state || (items[0].Expires != "") != deadline {
			t.Fatalf("want %s with deadline=%t, got %+v, %v", state, deadline, items, err)
		}
	}
	exchange := func(code string, want int) {
		t.Helper()
		if _, status, err := controller.exchange(ctx, code, csr); err != nil || status != want {
			t.Fatalf("want %d, got %d, %v", want, status, err)
		}
	}
	old, err := registry.Invite(ctx, "lab")
	if err != nil {
		t.Fatal(err)
	}
	exchange(old, http.StatusAccepted)
	if _, err := registry.db.ExecContext(ctx, "UPDATE hosts SET deadline = 0 WHERE name = 'lab'"); err != nil {
		t.Fatal(err)
	}
	check("expired", false)
	if registry.Approve(ctx, "lab", fingerprint) == nil {
		t.Fatal("approved an expired invitation")
	}
	code, err := registry.Invite(ctx, "lab")
	if err != nil {
		t.Fatal(err)
	}
	check("invited", true)
	exchange(old, http.StatusForbidden)
	if registry.Approve(ctx, "lab", fingerprint) == nil {
		t.Fatal("approved before the agent presented the new code")
	}
	exchange(code, http.StatusAccepted)
	check("pending approval", true)
	if err := registry.Approve(ctx, "lab", fingerprint); err != nil {
		t.Fatal(err)
	}
	exchange(code, http.StatusOK)
	check("enrolled", false)
}

func TestInventoryPreservesLegacyPollBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var legacy struct {
			Version   int       `json:"version"`
			Resources Resources `json:"resources"`
			Statuses  []Status  `json:"statuses"`
		}
		if decode(w, r, &legacy, 1<<20) != nil || legacy.Version != Version {
			http.Error(w, "legacy poll rejected", http.StatusBadRequest)
			return
		}
		send(w, http.StatusOK, Reply{Version: Version})
	}))
	defer server.Close()
	client := hostClient{url: server.URL}
	report := Poll{Version: Version, Inventory: &Inventory{Agent: buildinfo.Info{Version: "fixture"}}}
	postStatus(t, client, server.Client(), "/v2/poll", report, &Reply{}, 200)
}

func TestExecutorRestartUsesExistingContainerAndRetainsExit(t *testing.T) {
	ctx := t.Context()
	testEngine := &memoryEngine{}
	path := filepath.Join(t.TempDir(), "tasks.db")
	profiles := map[string]Profile{"general": {Image: "fixture:1", CPUs: 1, MemoryBytes: 64 << 20, MinFreeBytes: 100}}
	open := func() *executor {
		store, err := openExecutor(ctx, path, testEngine, profiles)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.db.Close() })
		return store
	}
	exec := open()
	resources := Resources{CPUs: 2, FreeRAM: 512 << 20, Disks: []Disk{{Path: "/docker", FreeBytes: 1000}}}
	command := Assignment{ID: "job-1", Profile: "general", JIT: base64.StdEncoding.EncodeToString([]byte("test-secret"))}
	accept := func(a Assignment, caps Resources) {
		t.Helper()
		if err := exec.accept(ctx, a, caps, "/docker"); err != nil {
			t.Fatal(err)
		}
	}
	prepareCommand := hostCommand(command, Prepare)
	accept(prepareCommand, resources)
	assertPhase(t, exec, command.ID, Prepared)
	if testEngine.creates != 0 {
		t.Fatal("started preparing a container before the first prepared report")
	}
	accept(command, resources)
	assertPhase(t, exec, command.ID, Starting)
	if testEngine.starts != 1 || testEngine.creates != 1 {
		t.Fatal("expected exactly one Docker create and start")
	}
	if err := exec.db.Close(); err != nil {
		t.Fatal(err)
	}
	exec = open()
	accept(command, resources)
	if err := exec.observe(ctx, []Status{assertPhase(t, exec, command.ID, Starting)}); err != nil {
		t.Fatal(err)
	}
	assertPhase(t, exec, command.ID, Running)
	testEngine.item.State, testEngine.item.ExitCode = "exited", 7
	if err := exec.observe(ctx, []Status{assertPhase(t, exec, command.ID, Running)}); err != nil {
		t.Fatal(err)
	}
	finished := assertPhase(t, exec, command.ID, Exited)
	if finished.ExitCode == nil || *finished.ExitCode != 7 {
		t.Fatal("runner exit code was not retained")
	}
	if err := exec.cleanup(ctx, []Status{finished}); err != nil {
		t.Fatal(err)
	}
	accept(command, resources)
	assertPhase(t, exec, command.ID, Cleaned)
	accept(Assignment{ID: "unknown", Profile: "android", JIT: command.JIT}, resources)
	assertPhase(t, exec, "unknown", Rejected)
	resources.Disks[0].FreeBytes = 10
	accept(Assignment{ID: "full", Profile: "general", JIT: command.JIT}, resources)
	assertPhase(t, exec, "full", Rejected)
	if testEngine.creates != 1 || testEngine.starts != 1 || testEngine.removes != 1 {
		t.Fatalf("unexpected Docker operations: %+v", testEngine)
	}
	data, err := os.ReadFile(path)
	if err != nil || bytes.Contains(data, []byte(command.JIT)) {
		t.Fatalf("unexpected task database contents: %v", err)
	}
}

func TestCanceledPreparationCannotBeStartedByLateCommand(t *testing.T) {
	ctx := t.Context()
	fixture := &memoryEngine{}
	store, err := openExecutor(ctx, filepath.Join(t.TempDir(), "tasks.db"), fixture,
		map[string]Profile{"general": {Image: "fixture", CPUs: 1, MemoryBytes: 100, MinFreeBytes: 100}})
	if err != nil {
		t.Fatal(err)
	}
	defer store.db.Close()
	caps := Resources{CPUs: 1, FreeRAM: 100, Disks: []Disk{{Path: "/docker", FreeBytes: 100}}}
	command := Assignment{ID: "job-1", Profile: "general", JIT: "YWJjZA=="}
	for _, step := range []Assignment{hostCommand(command, Prepare), hostCommand(command, Cancel), command} {
		if err := store.accept(ctx, step, caps, "/docker"); err != nil {
			t.Fatal(err)
		}
	}
	assertPhase(t, store, command.ID, Cleaned)
	if fixture.creates != 0 || fixture.starts != 0 {
		t.Fatalf("canceled preparation was started by a late delivery: %+v", fixture)
	}
}

func hostCommand(original Assignment, action string) Assignment {
	return Assignment{ID: original.ID, Profile: original.Profile, Action: action}
}

func TestUncertainStartDoesNotRetry(t *testing.T) {
	ctx := t.Context()
	fixture := &memoryEngine{startError: errors.New("lost start acknowledgement")}
	store, err := openExecutor(ctx, filepath.Join(t.TempDir(), "tasks.db"), fixture,
		map[string]Profile{"general": {Image: "fixture", CPUs: 1, MemoryBytes: 100, MinFreeBytes: 100}})
	if err != nil {
		t.Fatal(err)
	}
	defer store.db.Close()
	caps := Resources{CPUs: 1, FreeRAM: 100, Disks: []Disk{{Path: "/docker", FreeBytes: 100}}}
	cmd := Assignment{ID: "job-1", Profile: "general", JIT: "YWJjZA=="}
	for range 3 {
		if err := store.accept(ctx, cmd, caps, "/docker"); err != nil {
			t.Fatal(err)
		}
	}
	assertPhase(t, store, cmd.ID, Blocked)
	if fixture.starts != 1 {
		t.Fatalf("uncertain start was retried %d times", fixture.starts)
	}
}

func TestDockerRunnerLifecycle(t *testing.T) {
	image := os.Getenv("RUNRS_RUNR_TEST_IMAGE")
	if image == "" {
		t.Skip("set RUNRS_RUNR_TEST_IMAGE to a locally built runner image")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	engine := docker{socket: "/var/run/docker.sock", host: fmt.Sprintf("test-%x", randBytes()[:6])}
	command := Assignment{ID: "offline", Profile: "general", JIT: base64.StdEncoding.EncodeToString([]byte("fictional config for offline test"))}
	profile := Profile{Image: image, CPUs: 1, MemoryBytes: 512 << 20, MinFreeBytes: 1}
	item, err := engine.Create(ctx, command.ID, profile)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// This ID belongs to the container created above.
		_ = engine.command(context.Background(), "container", "rm", "-f", "-v", item.ID).Run()
	})
	if err := engine.Start(item, command.JIT); err != nil {
		t.Fatal(err)
	}
	for {
		checked, err := engine.Inspect(ctx, command.ID)
		if err != nil {
			t.Fatal(err)
		}
		if checked.State == "exited" {
			if checked.ExitCode == 0 || checked.ExitCode == 2 {
				t.Fatalf("expected the runner to reject the fixture, got %d", checked.ExitCode)
			}
			break
		}
		if !pause(ctx, 200*time.Millisecond) {
			t.Fatal("runner did not exit")
		}
	}
	meta, err := engine.command(ctx, "container", "inspect", item.ID).Output()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(meta), command.JIT) || strings.Contains(string(meta), "ACTIONS_RUNNER_INPUT_JITCONFIG") {
		t.Fatal("runner configuration appeared in container metadata")
	}
	if err := engine.Remove(ctx, item); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Inspect(ctx, command.ID); !errors.Is(err, errMissing) {
		t.Fatalf("container remained after cleanup: %v", err)
	}
}

type memoryEngine struct {
	item                     container
	creates, starts, removes int
	startError               error
}

func (m *memoryEngine) Inspect(context.Context, string) (container, error) {
	if m.item.ID == "" {
		return container{}, errMissing
	}
	return m.item, nil
}

func (m *memoryEngine) Create(_ context.Context, id string, profile Profile) (container, error) {
	m.creates++
	m.item = container{ID: id, State: "created", ProfileHash: profileHash(profile)}
	return m.item, nil
}

func (m *memoryEngine) Start(container, string) error {
	m.starts++
	if m.startError == nil {
		m.item.State = "running"
	}
	return m.startError
}

func (m *memoryEngine) Stop(context.Context, container) error { m.item.State = "exited"; return nil }

func (m *memoryEngine) Remove(context.Context, container) error {
	m.removes++
	m.item = container{}
	return nil
}

func assertPhase(t *testing.T, exec *executor, id, phase string) Status {
	t.Helper()
	statuses, err := exec.statuses(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, status := range statuses {
		if status.ID == id && status.Phase == phase {
			return status
		}
	}
	t.Fatalf("expected %s in %s, got %+v", id, phase, statuses)
	return Status{}
}

func testCSR(t *testing.T) ([]byte, []byte) {
	t.Helper()
	key, err := newKey()
	if err != nil {
		t.Fatal(err)
	}
	csr, err := createCSR(key)
	if err != nil {
		t.Fatal(err)
	}
	return key, csr
}

func postStatus(t *testing.T, client hostClient, httpClient *http.Client, path string, body, response any, want int) {
	t.Helper()
	status, err := client.post(t.Context(), httpClient, path, body, response)
	if status != want || (err != nil && want < 400) {
		t.Fatalf("%s: got status %d and error %v, want %d", path, status, err, want)
	}
}

func testAuthority(t *testing.T, now time.Time) (*Authority, tls.Certificate) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ca := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test CA"},
		NotBefore: now.Add(-30 * 24 * time.Hour), NotAfter: now.Add(30 * 24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	serverKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(2), IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	server, err := x509.CreateCertificate(rand.Reader, template, cert, &serverKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	return &Authority{cert, caKey, pool}, tls.Certificate{Certificate: [][]byte{server}, PrivateKey: serverKey}
}
