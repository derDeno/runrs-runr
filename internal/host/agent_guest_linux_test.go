package host

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/pem"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/derDeno/runrs-runr/internal/bootstrap"
)

// Opt-in only in an isolated Linux test image with a real, unconfigured runner.
func TestNativeGuestInvalidJIT(t *testing.T) {
	if os.Getenv("RUNRS_GUEST_SMOKE") != "1" {
		t.Skip("requires disposable guest image")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	const uuid = "aaaaaaaa-2222-3333-4444-555555555555"
	dir := t.TempDir()
	t.Setenv("CREDENTIALS_DIRECTORY", dir)
	path := filepath.Join(dir, "vm-uuid")
	if err := os.WriteFile(path, []byte(uuid), 0600); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(path)
	s := httptest.NewTLSServer(nil)
	defer s.Close()
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ln.(*net.TCPListener).SetDeadline(time.Now().Add(10 * time.Second))
	done := make(chan error, 1)
	go func() { done <- RunNativeGuest(ctx, "https://"+ln.Addr().String(), ca) }()
	raw, err := ln.Accept()
	if err != nil {
		select {
		case e := <-done:
			t.Fatal(e)
		default:
			t.Fatal(err)
		}
	}
	defer raw.Close()
	data, err := os.ReadFile(bootstrap.File)
	if err != nil {
		t.Fatal(err)
	}
	id, err := bootstrap.Parse(data, uuid)
	if err != nil {
		t.Fatal(err)
	}
	conn := tls.Server(raw, &tls.Config{Certificates: s.TLS.Certificates, ClientAuth: tls.RequireAnyClientCert, MinVersion: tls.VersionTLS13, NextProtos: []string{bootstrap.NativeProtocol}})
	if err := conn.HandshakeContext(ctx); err != nil || !id.Key.Equal(conn.ConnectionState().PeerCertificates[0].PublicKey) {
		t.Fatal("identity mismatch", err)
	}
	stream := NewGuestStream(conn)
	assignment := Assignment{ID: "rr-test", Profile: "general", Action: Prepare}
	for i := 0; i < 12; i++ {
		var report GuestReport
		if err := stream.Receive(&report, 5*time.Second); err != nil {
			t.Fatal(err)
		}
		if report.Manifest.RunnerVersion == "" || report.CPUs == 0 {
			t.Fatal("missing manifest")
		}
		var reply GuestReply
		switch report.Phase {
		case "":
			if i != 0 {
				t.Fatal("missing preparation")
			}
			reply.Assignment = &assignment
		case Prepared:
			if i != 1 {
				t.Fatal("repeated preparation")
			}
			assignment.Action, assignment.JIT = Start, "bm90LWEtaml0LWNvbmZpZw=="
			reply.Assignment = &assignment
		case Running:
		case Exited:
			if report.ExitCode == 0 || report.ExitCode == 125 {
				t.Fatalf("expected listener rejection, exit %d", report.ExitCode)
			}
			files, _ := filepath.Glob(filepath.Join(guestDir, "_diag", "Runner*.log"))
			parsed := false
			for _, file := range files {
				raw, err := os.ReadFile(file)
				if err == nil && bytes.Contains(raw, []byte("JsonReaderException")) {
					parsed = true
				}
				if bytes.Contains(raw, []byte(assignment.JIT)) {
					t.Fatal("JIT visible in runner diagnostic")
				}
			}
			if !parsed {
				t.Fatal("runner failed before decoding the invalid JIT")
			}
			t.Logf("Runner %s rejected invalid JIT with exit %d", report.Manifest.RunnerVersion, report.ExitCode)
			reply.Finished = true
		default:
			t.Fatal("unexpected state")
		}
		if err := stream.Send(reply); err != nil {
			t.Fatal(err)
		}
		if reply.Finished {
			if err := <-done; err == nil {
				t.Fatal("expected failure")
			}
			if _, err := os.Stat(bootstrap.File); !os.IsNotExist(err) {
				t.Fatal("guest identity left behind")
			}
			return
		}
	}
	t.Fatal("runner did not exit")
}

func TestGuestLostConnection(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "bin"), 0700); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n[ \"$#\" = 1 ] && [ \"$1\" = run ] && [ \"$ACTIONS_RUNNER_INPUT_JITCONFIG\" = dGVzdA== ] || exit 2\ntrap 'echo stopped > result; exit 0' TERM\necho ready > result\nwhile :; do sleep 1; done\n"
	if err := os.WriteFile(filepath.Join(dir, "bin", "Runner.Listener"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	done := make(chan error, 1)
	go func() { done <- runGuestSession(t.Context(), client, GuestManifest{RunnerDir: dir}) }()
	stream := NewGuestStream(server)
	for _, phase := range []string{"", Prepared, Running} {
		var p GuestReport
		if err := stream.Receive(&p, 5*time.Second); err != nil || p.Phase != phase {
			t.Fatal("wrong guest phase", p.Phase, err)
		}
		if phase == Running {
			break
		}
		a := Assignment{ID: "rr-test", Profile: "general", Action: Prepare}
		if phase == Prepared {
			a.Action, a.JIT = Start, "dGVzdA=="
		}
		if err := stream.Send(GuestReply{Assignment: &a}); err != nil {
			t.Fatal(err)
		}
	}
	server.Close()
	if err := <-done; err == nil {
		t.Fatal("lost controller ignored")
	}
	data, _ := os.ReadFile(filepath.Join(dir, "result"))
	if string(data) != "stopped\n" {
		t.Fatal("process group not stopped")
	}
}

func TestGuestCacheEnvironment(t *testing.T) {
	for _, mode := range []string{"off", "preferred", "required"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, "bin"), 0700); err != nil {
				t.Fatal(err)
			}
			script := `#!/bin/sh
[ -z "$PLAYWRIGHT_DOWNLOAD_HOST$NODE_EXTRA_CA_CERTS$RUNRS_CACHE_TOKEN$NPM_CONFIG_REGISTRY" ] || exit 2
[ "$ACTIONS_RUNNER_INPUT_JITCONFIG" = dGVzdA== ] || exit 3
echo launched > result
`
			if err := os.WriteFile(filepath.Join(dir, "bin", "Runner.Listener"), []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			for _, key := range []string{"PLAYWRIGHT_DOWNLOAD_HOST", "NODE_EXTRA_CA_CERTS", "RUNRS_CACHE_TOKEN", "NPM_CONFIG_REGISTRY"} {
				t.Setenv(key, "private")
			}
			client, server := net.Pipe()
			defer client.Close()
			defer server.Close()
			done := make(chan error, 1)
			go func() { done <- runGuestSession(t.Context(), client, GuestManifest{RunnerDir: dir}) }()
			stream := NewGuestStream(server)
			receive := func() GuestReport {
				t.Helper()
				var p GuestReport
				if err := stream.Receive(&p, 6*time.Second); err != nil {
					t.Fatal(err)
				}
				return p
			}
			send := func(r GuestReply) {
				t.Helper()
				if err := stream.Send(r); err != nil {
					t.Fatal(err)
				}
			}
			receive()
			if mode != "off" {
				srv := httptest.NewTLSServer(nil)
				srv.Close()
				send(GuestReply{Cache: &GuestCachePolicy{Mode: mode, Origin: srv.URL}})
				if report := receive(); report.CacheResult != GuestUnavailable || report.ID != "" {
					t.Fatal(report)
				}
			}
			a := Assignment{ID: "rr-test", Profile: "general", Action: Prepare}
			send(GuestReply{Assignment: &a})
			if mode == "required" {
				if err := <-done; err == nil {
					t.Fatal("accepted preparation without a verified source")
				}
				return
			}
			if p := receive(); p.Phase != Prepared || p.CacheResult != "" {
				t.Fatal(p)
			}
			a.Action, a.JIT = Start, "dGVzdA=="
			send(GuestReply{Assignment: &a})
			if p := receive(); p.Phase != Exited || p.ExitCode != 0 {
				t.Fatal(p)
			}
			send(GuestReply{Finished: true})
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(dir, "result")); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestGuestTemplateProbe(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "bin"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bin", "Runner.Listener"), []byte("abc"), 0644); err != nil {
		t.Fatal(err)
	}
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	done := make(chan error, 1)
	go func() { done <- runGuestSession(t.Context(), client, GuestManifest{RunnerDir: dir}) }()
	stream := NewGuestStream(server)
	var r GuestReport
	if err := stream.Receive(&r, 5*time.Second); err != nil || r.Probe != nil {
		t.Fatal("unexpected initial probe", err)
	}
	if err := stream.Send(GuestReply{Probe: true, Timezone: "UTC"}); err != nil {
		t.Fatal(err)
	}
	if err := stream.Receive(&r, 5*time.Second); err != nil || r.Probe == nil || r.Probe.Timezone != "UTC" || !r.Probe.Writable || len(r.Probe.AgentSHA256) != 64 || r.Probe.RunnerSHA256 != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Fatal("invalid probe", r.Probe, err)
	}
	if err := stream.Send(GuestReply{ProbeDone: true}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 {
		t.Fatal("probe left files", err)
	}
}

func TestGuestRightsMatrix(t *testing.T) {
	const base = "\nCapEff:\t0000000000000000\nNoNewPrivs:\t"
	for _, tc := range []struct {
		trust     GuestTrust
		nnp       string
		dockerGID int
		groups    []int
		ok        bool
	}{
		{"", "1", -1, []int{1000}, true},
		{"", "0", -1, nil, false},
		{"", "1", 998, nil, false},
		{"sudo", "0", -1, nil, true},
		{"sudo", "1", -1, nil, false},
		{"docker", "1", 998, []int{1000, 998}, true},
		{"docker", "1", 998, []int{1000, 998, 999}, false},
		{"docker", "0", 998, []int{998}, false},
		{"docker-sudo", "0", 998, []int{998}, true},
		{"docker-sudo", "0", -1, nil, false},
		{"root", "0", -1, nil, false},
	} {
		status := base + tc.nnp + "\n"
		if guestProcessAllowed(tc.trust, status, 1000, 1000, tc.groups, tc.dockerGID) != tc.ok || guestProcessAllowed(tc.trust, status, 0, 1000, tc.groups, tc.dockerGID) || guestProcessAllowed(tc.trust, "", 1000, 1000, tc.groups, tc.dockerGID) {
			t.Errorf("unexpected guest rights %+v", tc)
		}
	}
}

func TestGuestRightsRequireProbe(t *testing.T) {
	for _, trust := range []GuestTrust{"docker", "sudo", "docker-sudo"} {
		client, server := net.Pipe()
		defer client.Close()
		defer server.Close()
		done := make(chan error, 1)
		dir := t.TempDir()
		go func() { done <- runGuestSession(t.Context(), client, GuestManifest{Trust: trust, RunnerDir: dir}) }()
		stream := NewGuestStream(server)
		var r GuestReport
		if err := stream.Receive(&r, 5*time.Second); err != nil || !trust.Matches(r) {
			t.Fatal(r, err)
		}
		if err := stream.Send(GuestReply{Assignment: &Assignment{ID: "rr-test", Profile: "general", Action: Prepare}}); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err == nil {
			t.Fatal("unverified rights accepted")
		}
	}
}
