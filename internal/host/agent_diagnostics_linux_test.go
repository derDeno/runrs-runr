package host

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/derDeno/runrs-runr/internal/bootstrap"
	"golang.org/x/sys/unix"
)

func TestGuestDiagnosticsFiltering(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "_diag")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name, line string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(line), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const secret = "never-ship-this"
	write("Runner_old.log", "[time ERR  Runner] Permission denied")
	logs := newRunnerLogs(root)
	write("Worker_private.log", "[time INFO Runner] timeout\n[time ERR  Worker] No space left on device "+secret+"\n[time ERR  Worker] "+secret)
	write("other.log", "[time ERR  Runner] forbidden")
	if got := logs.sample(false); got != DiagChecked|DiagFound|DiagDisk|DiagOther {
		t.Fatal(got)
	}
	write("Runner_"+secret+".log", strings.Repeat("X", 130<<10)+"\n[time ERR  Runner] TLS handshake failed "+secret)
	write("secret", "[time ERR  Listener] forbidden")
	if err := os.Symlink("secret", filepath.Join(dir, "Worker_link.log")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(dir, "secret"), filepath.Join(dir, "Runner_link.log")); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(filepath.Join(dir, "Worker_pipe.log"), 0600); err != nil {
		t.Fatal(err)
	}
	got := logs.sample(true)
	if got != DiagChecked|DiagFound|DiagPartial|DiagDisk|DiagTLS|DiagOther {
		t.Fatal(got)
	}
	frame, err := json.Marshal(GuestReport{Diagnostics: got})
	if err != nil || bytes.Contains(frame, []byte(secret)) || bytes.Contains(frame, []byte(root)) {
		t.Fatal("leaked runner data")
	}
	if err := os.Rename(dir, dir+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dir+"-old", dir); err != nil {
		t.Fatal(err)
	}
	if d := newRunnerLogs(root).sample(true); d != DiagChecked|DiagPartial {
		t.Fatal(d)
	}
}

func TestGuestDiagnosticsSession(t *testing.T) {
	srv := httptest.NewTLSServer(nil)
	defer srv.Close()
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	for _, protocol := range []string{bootstrap.NativeProtocol, bootstrap.DiagnosticProtocol} {
		t.Run(protocol, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, "bin"), 0700); err != nil {
				t.Fatal(err)
			}
			script := "#!/bin/sh\nmkdir _diag\necho \"[time ERR  Listener] Name resolution failed $ACTIONS_RUNNER_INPUT_JITCONFIG\" > _diag/Runner_session.log\nexit 1\n"
			if err := os.WriteFile(filepath.Join(dir, "bin", "Runner.Listener"), []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			a, b := net.Pipe()
			defer a.Close()
			defer b.Close()
			client := tls.Client(a, &tls.Config{RootCAs: pool, ServerName: "127.0.0.1", NextProtos: []string{bootstrap.DiagnosticProtocol, bootstrap.NativeProtocol}})
			server := tls.Server(b, &tls.Config{Certificates: srv.TLS.Certificates, NextProtos: []string{protocol}})
			done := make(chan error, 1)
			go func() { done <- runGuestSession(t.Context(), client, GuestManifest{RunnerDir: dir}) }()
			stream := NewGuestStream(server)
			assign := Assignment{ID: "rr-test", Profile: "general", Action: Prepare}
			for i := 0; i < 6; i++ {
				var p GuestReport
				if err := stream.Receive(&p, 5*time.Second); err != nil {
					t.Fatal(err)
				}
				reply := GuestReply{}
				switch p.Phase {
				case "":
					reply.Assignment = &assign
				case Prepared:
					assign.Action, assign.JIT = Start, "dGVzdA=="
					reply.Assignment = &assign
				case Running:
				case Exited:
					want := GuestDiagnostics(0)
					if protocol == bootstrap.DiagnosticProtocol {
						want = DiagChecked | DiagFound | DiagDNS
					}
					if p.Diagnostics != want || p.ExitCode != 1 {
						t.Fatal(p.Diagnostics, p.ExitCode)
					}
					if err := stream.Send(GuestReply{Finished: true}); err != nil {
						t.Fatal(err)
					}
					if err := <-done; err == nil {
						t.Fatal("failed runner reported success")
					}
					return
				default:
					t.Fatal(p.Phase)
				}
				if err := stream.Send(reply); err != nil {
					t.Fatal(err)
				}
			}
			t.Fatal("no exit report")
		})
	}
}
