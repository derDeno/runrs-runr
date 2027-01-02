package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/derDeno/runrs-runr/internal/bootstrap"
	"github.com/derDeno/runrs-runr/internal/provider"
	"github.com/derDeno/runrs-runr/internal/provider/libvirt"
)

const helperVersion = 1

type helperRequest struct {
	Version int
	Action  string
	Machine libvirt.Config
	Filter  provider.Filter
	Spec    provider.Spec
	Create  provider.CreateRequest
	Change  provider.ChangeRequest
	Ref     provider.InstanceRef
	Count   int `json:",omitempty"`
	Members []string
}
type helperReply struct {
	Load                 *provider.NodeLoad `json:",omitempty"`
	MAC                  string             `json:",omitempty"`
	Catalog              *provider.Catalog  `json:",omitempty"`
	Version              int
	Action, UUID, Result string
	Size                 int64
	Capabilities         provider.Capabilities
	Inventory            provider.Inventory
	Plan                 provider.Plan
	Observation          provider.Observation
	Identity             bootstrap.Identity
}

var helperErrors = map[string]error{
	"permission": provider.ErrPermission, "invalid": provider.ErrInvalid, "capacity": provider.ErrCapacity,
	"conflict": provider.ErrConflict, "temporary": provider.ErrTemporary, "unknown": provider.ErrUnknown, "identity": bootstrap.ErrIdentity,
}

func serveKVM(ctx context.Context, root string, in io.Reader, out io.Writer, m *managedServer) error {
	var q helperRequest
	if decodeHelper(in, &q) != nil || q.Version != helperVersion {
		return provider.ErrInvalid
	}
	reply := helperReply{Version: helperVersion, Action: q.Action, UUID: q.Machine.UUID, Result: "ok"}
	ctx, cancel := context.WithTimeout(ctx, time.Hour)
	defer cancel()
	if err := q.handle(ctx, root, m, &reply); err != nil {
		reply.Result = "unknown"
		// A joined transport error must never hide an uncertain mutation.
		if !errors.Is(err, provider.ErrUnknown) {
			for code, known := range helperErrors {
				if errors.Is(err, known) {
					reply.Result = code
					break
				}
			}
		}
	}
	return json.NewEncoder(out).Encode(reply)
}

// The SSH client cannot select a libvirt URI, command or arbitrary file.
func machineUnder(root string, c libvirt.Config) bool {
	name := strings.TrimSuffix(filepath.Base(c.Template), ".raw")
	return root != "" && setupName.MatchString(name) && setupName.MatchString(c.Pool) && c.Template == filepath.Join(root, "templates", name+".raw") && c.Directory == filepath.Join(root, "pools", c.Pool)
}
func (q helperRequest) handle(ctx context.Context, root string, m *managedServer, r *helperReply) error {
	cfg := q.Machine
	if q.Action == "load" && root != "" && cfg.Directory == root {
		load, err := m.localNodeLoad(ctx)
		if err == nil {
			r.Load = &load
		}
		return err
	}
	if q.Action == "catalog" && root != "" && cfg.Directory == root {
		cat, err := m.discoverKVM(ctx, root)
		r.Catalog = &cat
		return err
	}
	if _, e := libvirt.New(cfg); e != nil || !machineUnder(root, cfg) {
		return provider.ErrInvalid
	}
	if info, e := os.Lstat(cfg.Directory); e == nil {
		if !info.IsDir() || info.Mode().Perm()&0022 != 0 {
			return provider.ErrPermission
		}
	} else if !errors.Is(e, os.ErrNotExist) {
		return provider.ErrPermission
	}
	var err error
	switch q.Action {
	case "preview":
		r.Size, err = m.previewMachine(ctx, cfg)
		return err
	case "space":
		return libvirt.CheckSpace(cfg, q.Count)
	case "mkdir":
		return makePoolDirectory(cfg.Directory)
	case "files":
		group := make([]scaleMember, len(q.Members))
		for i, id := range q.Members {
			group[i].external = id
		}
		return checkPoolFiles(cfg.Directory, group)
	}
	c, err := m.localClient(cfg)
	if err != nil {
		return err
	}
	var op provider.Operation
	switch q.Action {
	case "probe":
		r.Capabilities, err = c.Probe(ctx)
	case "inventory":
		r.Inventory, err = c.Inventory(ctx, q.Filter)
	case "validate":
		r.Plan, err = c.Validate(ctx, q.Spec)
	case "verify":
		err = c.VerifyTemplate(ctx)
	case "inspect":
		r.Observation, err = c.Inspect(ctx, q.Ref)
	case "mac":
		r.MAC, err = c.GuestMAC(ctx, q.Change.InstanceRequest)
	case "identity":
		r.Identity, err = c.Identity(ctx, q.Change.InstanceRequest)
	case "create":
		op, err = c.Create(ctx, q.Create)
	case "configure":
		op, err = c.Configure(ctx, q.Change)
	case "start":
		op, err = c.Start(ctx, q.Change.InstanceRequest)
	case "stop":
		op, err = c.Stop(ctx, q.Change.InstanceRequest)
	case "delete":
		op, err = c.Delete(ctx, q.Change.InstanceRequest)
	default:
		return provider.ErrInvalid
	}
	if op.Task != nil {
		return provider.ErrUnknown
	}
	return err
}

type remoteVM struct {
	name, pin string
	cfg       libvirt.Config
	spec      provider.Spec
}

func newRemoteVM(name, pin string, cfg libvirt.Config) (*remoteVM, error) {
	c, err := libvirt.New(cfg)
	if err != nil {
		return nil, err
	}
	v := &remoteVM{name, pin, cfg, c.Spec()}
	if _, err = v.target(); err != nil {
		return nil, err
	}
	return v, nil
}

func (v *remoteVM) target() (kvmRemote, error) {
	r, ok := kvmRemotes()[v.name]
	if !ok || r.pin != v.pin || r.Node != v.cfg.Node || !machineUnder(r.Root, v.cfg) {
		return kvmRemote{}, provider.ErrInvalid
	}
	return r, nil
}

func (v *remoteVM) call(ctx context.Context, q helperRequest) (helperReply, error) {
	var reply helperReply
	r, err := v.target()
	if err != nil {
		return reply, err
	}
	q.Machine = v.cfg
	return r.invoke(ctx, q)
}
func (r kvmRemote) invoke(ctx context.Context, q helperRequest) (helperReply, error) {
	var reply helperReply
	q.Version = helperVersion
	data, err := json.Marshal(q)
	if err != nil || len(data) > maxHelperBytes {
		return reply, provider.ErrInvalid
	}
	if q.Action != "create" && q.Action != "verify" && q.Action != "preview" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
	}
	if err = r.exchange(ctx, data, &reply); err != nil {
		return helperReply{}, err
	}
	if reply.Version != q.Version || reply.UUID != q.Machine.UUID || reply.Action != q.Action {
		return helperReply{}, provider.ErrUnknown
	}
	if reply.Result == "ok" {
		return reply, nil
	}
	if err = helperErrors[reply.Result]; err == nil {
		err = provider.ErrUnknown
	}
	return helperReply{}, err
}

func (v *remoteVM) Spec() provider.Spec { return v.spec }
func (v *remoteVM) Probe(ctx context.Context) (provider.Capabilities, error) {
	r, e := v.call(ctx, helperRequest{Action: "probe"})
	return r.Capabilities, e
}
func (v *remoteVM) Inventory(ctx context.Context, f provider.Filter) (provider.Inventory, error) {
	r, e := v.call(ctx, helperRequest{Action: "inventory", Filter: f})
	return r.Inventory, e
}
func (v *remoteVM) Validate(ctx context.Context, s provider.Spec) (provider.Plan, error) {
	r, e := v.call(ctx, helperRequest{Action: "validate", Spec: s})
	return r.Plan, e
}
func (v *remoteVM) VerifyTemplate(ctx context.Context) error {
	_, e := v.call(ctx, helperRequest{Action: "verify"})
	return e
}
func (v *remoteVM) Inspect(ctx context.Context, ref provider.InstanceRef) (provider.Observation, error) {
	r, e := v.call(ctx, helperRequest{Action: "inspect", Ref: ref})
	return r.Observation, e
}
func (v *remoteVM) GuestMAC(ctx context.Context, i provider.InstanceRequest) (string, error) {
	r, err := v.call(ctx, helperRequest{Action: "mac", Change: provider.ChangeRequest{InstanceRequest: i}})
	return r.MAC, err
}
func (v *remoteVM) Identity(ctx context.Context, i provider.InstanceRequest) (bootstrap.Identity, error) {
	r, e := v.call(ctx, helperRequest{Action: "identity", Change: provider.ChangeRequest{InstanceRequest: i}})
	if e == nil && (!r.Identity.Valid() || r.Identity.UUID != v.cfg.UUID) {
		return bootstrap.Identity{}, bootstrap.ErrIdentity
	}
	return r.Identity, e
}
func (v *remoteVM) Task(context.Context, provider.OperationRef) (provider.TaskStatus, error) {
	return provider.TaskStatus{}, provider.ErrInvalid
}
func (v *remoteVM) Create(ctx context.Context, c provider.CreateRequest) (provider.Operation, error) {
	_, e := v.call(ctx, helperRequest{Action: "create", Create: c})
	return provider.Operation{}, e
}
func (v *remoteVM) Configure(ctx context.Context, c provider.ChangeRequest) (provider.Operation, error) {
	_, e := v.call(ctx, helperRequest{Action: "configure", Change: c})
	return provider.Operation{}, e
}
func (v *remoteVM) Start(ctx context.Context, i provider.InstanceRequest) (provider.Operation, error) {
	_, e := v.call(ctx, helperRequest{Action: "start", Change: provider.ChangeRequest{InstanceRequest: i}})
	return provider.Operation{}, e
}
func (v *remoteVM) Stop(ctx context.Context, i provider.InstanceRequest) (provider.Operation, error) {
	_, e := v.call(ctx, helperRequest{Action: "stop", Change: provider.ChangeRequest{InstanceRequest: i}})
	return provider.Operation{}, e
}
func (v *remoteVM) Delete(ctx context.Context, i provider.InstanceRequest) (provider.Operation, error) {
	_, e := v.call(ctx, helperRequest{Action: "delete", Change: provider.ChangeRequest{InstanceRequest: i}})
	return provider.Operation{}, e
}

func makePoolDirectory(dir string) error {
	if err := os.Mkdir(dir, 0750); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return nil
}

func (p vmProvider) checkSpace(ctx context.Context, cfg libvirt.Config, count int) error {
	if !p.validKVM() {
		return errLocalCheck
	}
	if p.Remote == "" {
		return libvirt.CheckSpace(cfg, count)
	}
	v, err := newRemoteVM(p.Remote, p.RemotePin, cfg)
	if err != nil {
		return err
	}
	_, err = v.call(ctx, helperRequest{Action: "space", Count: count})
	return err
}

func (p vmProvider) storageCall(ctx context.Context, cfg libvirt.Config, action string, group []scaleMember) error {
	if !p.validKVM() {
		return errLocalCheck
	}
	if p.Remote == "" {

		if action == "mkdir" {
			return makePoolDirectory(cfg.Directory)
		}
		return checkPoolFiles(cfg.Directory, group)
	}
	v, err := newRemoteVM(p.Remote, p.RemotePin, cfg)
	if err != nil {
		return err
	}
	q := helperRequest{Action: action}
	for _, member := range group {
		q.Members = append(q.Members, member.external)
	}
	_, err = v.call(ctx, q)
	return err
}
