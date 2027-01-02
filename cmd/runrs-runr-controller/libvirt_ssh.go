package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/derDeno/runrs-runr/internal/provider"
	"github.com/derDeno/runrs-runr/internal/provider/libvirt"
	"golang.org/x/crypto/ssh"
)

const remoteScopePrefix = "libvirt-ssh-"
const helperCommand = "runrs-runr-controller -libvirt-helper"
const maxHelperBytes = 256 << 10

type kvmRemote struct {
	Address, User, HostKey, KeyFile, Root, Node string
	key                                         ssh.PublicKey
	scope, pin                                  string
}

func readKVMFile(path string, forbidden os.FileMode) ([]byte, error) {
	if !filepath.IsAbs(path) {
		return nil, provider.ErrInvalid
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&forbidden != 0 || info.Size() > maxHelperBytes {
		return nil, provider.ErrPermission
	}
	return os.ReadFile(path)
}

func decodeHelper(in io.Reader, dst any) error {
	data, err := io.ReadAll(io.LimitReader(in, maxHelperBytes+1))
	if err != nil || len(data) > maxHelperBytes {
		return provider.ErrInvalid
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if d.Decode(dst) != nil || d.Decode(new(any)) != io.EOF {
		return provider.ErrInvalid
	}
	return nil
}

// Only the operator can select an address, SSH identity or storage root.
// Keep the budget stable across client key rotation and provider aliases.
func kvmRemotes() map[string]kvmRemote {
	raw, err := readKVMFile(os.Getenv("RUNRS_LIBVIRT_REMOTES"), 0022)
	var targets map[string]kvmRemote
	if err != nil || decodeHelper(bytes.NewReader(raw), &targets) != nil {
		return nil
	}
	seen := map[string]bool{}
	for name, r := range targets {
		host, port, e := net.SplitHostPort(r.Address)
		n, pe := strconv.ParseUint(port, 10, 16)
		key, _, options, rest, ke := ssh.ParseAuthorizedKey([]byte(r.HostKey))
		if !setupName.MatchString(name) || e != nil || host == "" || pe != nil || n == 0 || !vmSegment.MatchString(r.User) || !vmSegment.MatchString(r.Node) || !filepath.IsAbs(r.KeyFile) || !filepath.IsAbs(r.Root) || r.Root == "/" || filepath.Clean(r.Root) != r.Root || ke != nil || len(options) != 0 || len(rest) != 0 || key.Type() != ssh.KeyAlgoED25519 {
			return nil
		}
		r.key = key
		r.scope = fmt.Sprintf("%s%x", remoteScopePrefix, sha256.Sum256(key.Marshal()))
		if seen[r.scope] || seen[r.Address] {
			return nil
		}
		seen[r.scope], seen[r.Address] = true, true
		binding, _ := json.Marshal([]string{name, r.scope, r.Address, r.User, r.Node, r.Root})
		r.pin = fmt.Sprintf("%x", sha256.Sum256(binding))
		targets[name] = r
	}
	return targets
}

func (p vmProvider) validKVM() bool {
	if p.LocalRoot == "" {
		return false
	}
	if p.Remote == "" {
		return p.RemotePin == "" && p.Scope == localScope && p.LocalRoot == localRoot()
	}
	r, ok := kvmRemotes()[p.Remote]
	return ok && p.RemotePin == r.pin && p.Scope == r.scope && p.LocalRoot == r.Root && p.Node == r.Node
}

func (p vmProvider) openVM(m *managedServer, cfg libvirt.Config) (localVM, error) {
	if !p.validKVM() {
		return nil, errLocalCheck
	}
	if p.Remote == "" {
		return m.localClient(cfg)
	}
	return newRemoteVM(p.Remote, p.RemotePin, cfg)
}

type helperBuffer struct {
	data    bytes.Buffer
	invalid bool
}

func (b *helperBuffer) Write(data []byte) (int, error) {
	if b.invalid || b.data.Len()+len(data) > maxHelperBytes {
		b.invalid = true
		return len(data), nil
	}
	return b.data.Write(data)
}

func (r kvmRemote) exchange(ctx context.Context, data []byte, reply *helperReply) error {
	raw, err := readKVMFile(r.KeyFile, 0077)
	if err != nil {
		return provider.ErrPermission
	}
	signer, err := ssh.ParsePrivateKey(raw)
	if err != nil {
		return provider.ErrPermission
	}
	timeout := 15 * time.Second
	conn, err := (&net.Dialer{Timeout: timeout}).DialContext(ctx, "tcp", r.Address)
	if err != nil {
		return provider.ErrTemporary
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	conn.SetDeadline(time.Now().Add(timeout))
	cc, ch, req, err := ssh.NewClientConn(conn, r.Address, &ssh.ClientConfig{
		User: r.User, Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)}, HostKeyAlgorithms: []string{ssh.KeyAlgoED25519}, HostKeyCallback: ssh.FixedHostKey(r.key),
	})
	if err != nil {
		return provider.ErrPermission
	}
	client := ssh.NewClient(cc, ch, req)
	defer client.Close()
	session, err := client.NewSession()
	if err != nil {
		return provider.ErrTemporary
	}
	defer session.Close()
	var out helperBuffer
	session.Stdin = bytes.NewReader(data)
	session.Stdout = &out
	if session.Start(helperCommand) != nil {
		return provider.ErrUnknown
	}
	conn.SetDeadline(time.Now().Add(time.Hour))
	if session.Wait() != nil || out.invalid || decodeHelper(&out.data, reply) != nil {
		return provider.ErrUnknown
	}
	return nil
}
