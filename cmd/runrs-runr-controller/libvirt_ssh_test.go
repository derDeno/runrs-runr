package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"encoding/pem"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/derDeno/runrs-runr/internal/bootstrap"
	"github.com/derDeno/runrs-runr/internal/provider"
	"github.com/derDeno/runrs-runr/internal/provider/libvirt"
	"golang.org/x/crypto/ssh"
)

func setupKVMSSH(t *testing.T, root string, m *managedServer) kvmRemote {
	t.Helper()
	_, hostKey, _ := ed25519.GenerateKey(nil)
	host, _ := ssh.NewSignerFromKey(hostKey)
	_, key, _ := ed25519.GenerateKey(nil)
	client, _ := ssh.NewSignerFromKey(key)
	block, _ := ssh.MarshalPrivateKey(key, "")
	dir := t.TempDir()
	file := filepath.Join(dir, "identity")
	if err := os.WriteFile(file, pem.EncodeToMemory(block), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{PublicKeyCallback: func(c ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
		if c.User() != "tester" || !bytes.Equal(k.Marshal(), client.PublicKey().Marshal()) {
			return nil, provider.ErrPermission
		}
		return nil, nil
	}}
	cfg.AddHostKey(host)
	listener, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { listener.Close() })
	ctx := t.Context()
	go func() {
		for {
			conn, e := listener.Accept()
			if e != nil {
				return
			}
			go fakeKVMSSH(ctx, conn, cfg, root, m)
		}
	}()
	r := kvmRemote{Address: listener.Addr().String(), User: "tester", HostKey: string(ssh.MarshalAuthorizedKey(host.PublicKey())), KeyFile: file, Root: root, Node: "kvm01"}
	t.Setenv("RUNRS_LIBVIRT_REMOTES", filepath.Join(dir, "targets.json"))
	writeRemote(t, r)
	return kvmRemotes()["lab"]
}
func writeRemote(t *testing.T, r kvmRemote) {
	raw, _ := json.Marshal(map[string]kvmRemote{"lab": r})
	if err := os.WriteFile(os.Getenv("RUNRS_LIBVIRT_REMOTES"), raw, 0600); err != nil {
		t.Fatal(err)
	}
}
func fakeKVMSSH(ctx context.Context, conn net.Conn, cfg *ssh.ServerConfig, root string, m *managedServer) {
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(10 * time.Second))
	server, channels, reqs, e := ssh.NewServerConn(conn, cfg)
	if e != nil {
		return
	}
	defer server.Close()
	go ssh.DiscardRequests(reqs)
	for cmd := range channels {
		if cmd.ChannelType() != "session" {
			return
		}
		ch, requests, e := cmd.Accept()
		if e != nil {
			return
		}
		for req := range requests {
			var body struct{ Command string }
			if req.Type != "exec" || ssh.Unmarshal(req.Payload, &body) != nil || body.Command != helperCommand {
				return
			}
			req.Reply(true, nil)
			if serveKVM(ctx, root, ch, ch, m) != nil {
				return
			}
			ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
			ch.Close()
			break
		}
	}
}

type identityVM struct{ localVM }

func (identityVM) Identity(_ context.Context, i provider.InstanceRequest) (bootstrap.Identity, error) {
	return bootstrap.Identity{UUID: i.Instance.UUID, Key: bytes.Repeat([]byte{7}, ed25519.PublicKeySize)}, nil
}
func (identityVM) GuestMAC(_ context.Context, i provider.InstanceRequest) (string, error) {
	if i.Instance.UUID == "" {
		return "", provider.ErrConflict
	}
	return "52:54:00:ab:cd:01", nil
}

func TestLibvirtSSHBinding(t *testing.T) {
	r := setupKVMSSH(t, "/kvm", &managedServer{kvmOpen: func(libvirt.Config) (localVM, error) { return identityVM{}, nil }})
	cfg := libvirt.Config{Node: r.Node, UUID: localUUID(), Pool: "small", Template: "/kvm/templates/linux.raw", Directory: "/kvm/pools/small", SHA256: strings.Repeat("a", 64), Resources: provider.Resources{CPUs: 1, MemoryMiB: 512, DiskGiB: 1, Network: "isolated"}}
	v, e := newRemoteVM("lab", r.pin, cfg)
	if e != nil {
		t.Fatal(e)
	}
	request := provider.InstanceRequest{Instance: provider.Observation{UUID: cfg.UUID}}
	if mac, err := v.GuestMAC(t.Context(), request); err != nil || mac != "52:54:00:ab:cd:01" {
		t.Fatal(mac, err)
	}
	id, err := v.Identity(t.Context(), request)
	if err != nil || !id.Valid() || id.UUID != cfg.UUID || id.Key[0] != 7 {
		t.Fatal("identity", id, err)
	}
	request.Instance.UUID = localUUID()
	if _, err = v.Identity(t.Context(), request); err != bootstrap.ErrIdentity {
		t.Fatal("wrong UUID", err)
	}
	if err = r.exchange(t.Context(), []byte("{}"), &helperReply{}); err != provider.ErrUnknown {
		t.Fatal("lost reply", err)
	}
	_, other, _ := ed25519.GenerateKey(nil)
	wrong, _ := ssh.NewSignerFromKey(other)
	r.HostKey = string(ssh.MarshalAuthorizedKey(wrong.PublicKey()))
	writeRemote(t, r)
	if _, e = v.target(); e == nil {
		t.Fatal("accepted changed host binding")
	}
	changed := kvmRemotes()["lab"]
	if e = changed.exchange(t.Context(), nil, &helperReply{}); e != provider.ErrPermission {
		t.Fatal("accepted incorrect host key", e)
	}
	cfg.Directory = "/outside"
	if e = (helperRequest{Action: "mkdir", Machine: cfg}).handle(t.Context(), r.Root, nil, nil); e != provider.ErrInvalid {
		t.Fatal("accepted outside directory", e)
	}
	if e = serveKVM(t.Context(), r.Root, strings.NewReader(`{"Version":1,"command":"anything"}`), nil, nil); e == nil {
		t.Fatal("unknown field")
	}
	if e = os.Chmod(r.KeyFile, 0644); e != nil {
		t.Fatal(e)
	}
	if _, e = readKVMFile(r.KeyFile, 0077); e == nil {
		t.Fatal("read exposed key")
	}
}
