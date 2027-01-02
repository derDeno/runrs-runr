package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/derDeno/runrs-runr/internal/bootstrap"
	"github.com/derDeno/runrs-runr/internal/control"
	"github.com/derDeno/runrs-runr/internal/github"
	"github.com/derDeno/runrs-runr/internal/pool"
	"github.com/derDeno/runrs-runr/internal/provider"
	"github.com/derDeno/runrs-runr/internal/provider/libvirt"
	"github.com/derDeno/runrs-runr/internal/scheduler"
	"github.com/derDeno/runrs-runr/internal/state"
)

type kvmPlan struct {
	Remote        string `json:",omitempty"`
	RemotePin     string `json:",omitempty"`
	PoolApproval  string `json:",omitempty"`
	Machine       libvirt.Config
	Native        scheduler.GuestConfig
	Bootstrap     bootstrapConfig
	RunnerGroupID int64
}

func (p kvmPlan) route(settings github.Settings) error {
	if len(settings.Profiles) != 1 || settings.Profiles[p.Native.Profile] != "rr-vm-libvirt-"+p.Machine.Pool || len(settings.Apps) != 1 || len(settings.Apps[0].Installations) != 1 {
		return provider.ErrInvalid
	}
	i := settings.Apps[0].Installations[0]
	if i.ID != p.Native.InstallationID || i.RunnerGroupID != p.RunnerGroupID {
		return provider.ErrConflict
	}
	return nil
}
func (p kvmPlan) approval() string {
	data, _ := json.Marshal(p)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}
func runLibvirt(ctx context.Context, file, action, data, approval string, w io.Writer) error {
	var plan kvmPlan
	raw, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&plan) != nil || d.Decode(new(any)) != io.EOF {
		return provider.ErrInvalid
	}
	var c localVM
	if plan.RemotePin != "" {
		return provider.ErrInvalid
	}
	if plan.Remote != "" {
		plan.RemotePin = kvmRemotes()[plan.Remote].pin
		c, err = newRemoteVM(plan.Remote, plan.RemotePin, plan.Machine)
	} else {
		c, err = libvirt.New(plan.Machine)
	}
	if err != nil {
		return err
	}
	n := plan.Native
	if n.Manifest.Trust != "" || plan.PoolApproval != "" || n.Validate() != nil || n.Profile != "vm-libvirt-"+plan.Machine.Pool || n.PoolLimit > 1 || n.Manifest.Arch != "amd64" || n.GitHubConfig == "" || plan.RunnerGroupID <= 0 || plan.Bootstrap.Listen == "" || plan.Bootstrap.CertFile == "" || plan.Bootstrap.KeyFile == "" || n.Budget.CPUs > plan.Machine.Resources.CPUs || n.Budget.MemoryBytes > uint64(plan.Machine.Resources.MemoryMiB)<<20 {
		return provider.ErrInvalid
	}
	if action == "preview" {
		if approval != "" {
			return provider.ErrInvalid
		}
		if _, err = c.Validate(ctx, c.Spec()); err != nil {
			return err
		}
		if err = c.VerifyTemplate(ctx); err != nil {
			return err
		}
		settings, err := github.LoadSettings(n.GitHubConfig)
		if err != nil {
			return err
		}
		if err = plan.route(settings); err != nil {
			return err
		}
		return json.NewEncoder(w).Encode(struct {
			Plan     kvmPlan
			Approval string
		}{plan, plan.approval()})
	}
	switch action {
	case "status":
		if approval != "" {
			return provider.ErrInvalid
		}
	case "clone", "start", "run", "stop", "reconcile", "delete":
		if approval != plan.approval() {
			return errors.New("libvirt plan approval mismatch")
		}
	default:
		return provider.ErrInvalid
	}
	lock, err := state.LockController(data)
	if err != nil {
		return err
	}
	defer lock.Close()
	operator, err := state.LockOperator(data)
	if err != nil {
		return err
	}
	defer operator.Close()
	if _, err := os.Stat(filepath.Join(data, "setup.db")); !errors.Is(err, os.ErrNotExist) {
		return errors.New("use a dedicated libvirt pilot state directory")
	}
	store, err := control.Open(ctx, filepath.Join(data, "control.db"))
	if err != nil {
		return err
	}
	policy, err := store.Read(ctx)
	store.Close()
	if err != nil {
		return err
	}
	if action != "status" && (policy.ProviderRestoreLock || policy.StartsPaused && (action == "clone" || action == "start" || action == "run")) {
		return provider.ErrPermission
	}
	db, err := scheduler.OpenStore(ctx, filepath.Join(data, "pilot.db"))
	if err != nil {
		return err
	}
	defer db.Close()
	j := pool.Clones{DB: db, Now: time.Now}
	result, err := plan.execute(ctx, c, j, data, action)
	if action == "status" && result != nil {
		return errors.Join(err, json.NewEncoder(w).Encode(result))
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(w).Encode(result)
}

func (p kvmPlan) execute(ctx context.Context, c provider.Provider, j pool.Clones, data, action string) (any, error) {
	return p.operate(ctx, c, j, data, action, nil)
}
func (p kvmPlan) operate(ctx context.Context, c provider.Provider, j pool.Clones, data, action string, w *realPool) (any, error) {
	m := p.Machine
	ready := "cloned"
	providerID := "libvirt"
	if w != nil {
		ready = "prepared"
		providerID = w.p.Name
		if err := w.guard(ctx); err != nil {
			return nil, err
		}
	}
	approval := p.approval()
	id := provider.Identity{InstanceID: "lv-" + m.UUID, OwnerID: "lv-" + approval, Generation: 1}
	spec := provider.Spec{Target: provider.InstanceRef{ExternalID: m.UUID, Node: m.Node}, ResourcePool: m.Pool, Storage: m.Directory, TemplateRevision: m.SHA256}
	request := provider.CreateRequest{RequestID: approval, Identity: id, Spec: spec}
	raw, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	if action == "clone" {
		if w == nil {
			var count int
			if err = j.DB.QueryRowContext(ctx, "SELECT count(*) FROM vm_instances WHERE state!='deleted'").Scan(&count); err != nil {
				return nil, err
			}
			if count != 0 {
				return nil, provider.ErrCapacity
			}
		}
		if _, err = c.Validate(ctx, spec); err != nil {
			return nil, err
		}
		clone := pool.Clone{Request: request, PoolID: m.Pool, PoolRevision: 1, Connection: provider.Connection{ID: "libvirt", ClusterScope: "libvirt-" + m.Node}, Deadline: j.Now().Add(30 * time.Minute)}
		if w != nil {
			clone.AutomaticPool = &w.item
			clone.PoolRevision = int64(w.revision)
			clone.Connection = w.item.Connection
			clone.Deadline = j.Now().Add(time.Duration(w.item.CloneSeconds) * time.Second)
			if err = w.guardNew(ctx); err != nil {
				return nil, err
			}
		}
		if err = j.ClaimPilot(ctx, clone, raw); err != nil {
			return nil, err
		}
		op, err := c.Create(ctx, request)
		if err != nil || op.Task != nil {
			return nil, errors.Join(provider.ErrUnknown, err)
		}
	}
	job, err := j.Pilot(ctx, id.InstanceID)
	if err != nil {
		return nil, err
	}
	if job.RequestID != approval || !bytes.Equal(raw, job.Plan) || job.Generation != 1 {
		return nil, provider.ErrConflict
	}
	var limits provider.Lifecycle
	if w != nil {
		limits = w.item.Lifecycle
	}
	pending, err := j.PendingPilot(ctx, job, limits)
	if err != nil {
		return nil, err
	}
	if action == "status" {
		job.Operation = pending
		inv, err := c.Inventory(ctx, provider.Filter{})
		return struct {
			Job       pool.PilotClone
			Inventory provider.Inventory
		}{job, inv}, err
	}
	v, err := c.Inspect(ctx, spec.Target)
	if err != nil {
		return nil, err
	}
	if v.Identity != id || v.Ref != spec.Target || v.UUID != m.UUID || v.Template || !v.CloneComplete || v.Resources != m.Resources || v.TemplateRevision != m.SHA256 || v.ResourcePool != m.Pool {
		return nil, provider.ErrConflict
	}
	r := provider.InstanceRequest{RequestID: approval, Instance: v}
	if action == "clone" || action == "confirm-copy" && w != nil {
		if v.Running || job.State != "cloning" {
			return nil, provider.ErrConflict
		}
		if _, err = c.Configure(ctx, provider.ChangeRequest{InstanceRequest: r, Resources: m.Resources}); err != nil {
			return nil, err
		}
		job.Volume = filepath.Join(m.Directory, "rr-"+m.UUID+".raw")
		job.Digest = approval
		if err = j.FinishLocalClone(ctx, job, v.UUID, providerID, w != nil); err != nil {
			return nil, err
		}
		return j.Pilot(ctx, id.InstanceID)
	}
	if job.UUID != v.UUID || job.Digest != approval || job.Volume != filepath.Join(m.Directory, "rr-"+m.UUID+".raw") {
		return nil, provider.ErrConflict
	}
	if pending != nil && pending.Action != action {
		return nil, provider.ErrUnknown
	}
	var next string
	var call func(context.Context, provider.InstanceRequest) (provider.Operation, error)
	switch action {
	case "start":
		if job.State != ready || job.Consumed || pending == nil && v.Running {
			return nil, provider.ErrConflict
		}
		next, call = "running", c.Start
	case "stop":
		if job.State != "running" {
			return nil, provider.ErrConflict
		}
		next, call = "stopped", c.Stop
	case "delete":
		if v.Running || job.State != "stopped" && job.State != ready {
			return nil, provider.ErrConflict
		}
		var held bool
		if err = j.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM reservations WHERE host=? AND phase!='closed')", "vm:"+id.InstanceID).Scan(&held); err != nil || held {
			return nil, errors.Join(provider.ErrConflict, err)
		}
		next, call = "deleted", c.Delete
	case "run", "reconcile":
		if action == "run" && (job.State != "running" || !v.Running || job.Consumed) || action == "reconcile" && (job.State != "stopped" || v.Running) {
			return nil, provider.ErrConflict
		}
		if w != nil {
			return job, w.localSession(ctx, p, job, r, action)
		}
		lv, ok := c.(localVM)
		if !ok {
			return nil, provider.ErrInvalid
		}
		return job, p.session(ctx, lv, j, job, r, data, action)
	default:
		return nil, provider.ErrInvalid
	}
	// Never repeat an uncertain mutation. Only confirm a previously observed result.
	confirmed := action == "stop" && !v.Running || action == "start" && v.Running
	if pending == nil {
		if w != nil {
			guard := w.guard
			if action == "start" {
				guard = w.guardNew
			}
			if err = guard(ctx); err != nil {
				return nil, err
			}
		}
		req, err := j.BeginPilotAction(ctx, job, action, limits)
		if err != nil {
			return nil, err
		}
		pending = &pool.PilotAction{ID: req, Action: action}
		if !confirmed {
			r.RequestID = req
			if w != nil {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, w.item.Lifecycle.ActionTimeout(action))
				defer cancel()
			}
			op, err := call(ctx, r)
			if err != nil || op.Task != nil {
				return nil, errors.Join(provider.ErrUnknown, err)
			}
		}
	} else if !confirmed {
		return nil, provider.ErrUnknown
	}
	if err = j.CompletePilotAction(ctx, job, *pending, next, approval, "verified"); err != nil {
		return nil, err
	}
	return j.Pilot(ctx, id.InstanceID)
}

func (p kvmPlan) session(ctx context.Context, c localVM, j pool.Clones, job pool.PilotClone, r provider.InstanceRequest, data, action string) error {
	cfg := nativeConfig{Native: p.Native, Bootstrap: p.Bootstrap}
	verify := func(ctx context.Context) error {
		v, err := c.Inspect(ctx, r.Instance.Ref)
		if err != nil {
			return err
		}
		if v != r.Instance {
			return provider.ErrConflict
		}
		return nil
	}
	return runIsolatedPilot(ctx, j, job, cfg, data, action, p.route, verify, func(cert tls.Certificate, observer *github.Observer, operator *control.Store, gh *github.Pilot) error {
		read := func(ctx context.Context) (bootstrap.Identity, error) { return c.Identity(ctx, r) }
		// This domain has only the identity port, never a guest agent file channel.
		isolated := func(ctx context.Context) (bool, error) { err := verify(ctx); return err == nil, err }
		return serveBoundGuest(ctx, j, job, cfg, data, cert, observer, operator, gh, nil, guestChecks{identity: read, locked: isolated, running: verify})
	})
}
