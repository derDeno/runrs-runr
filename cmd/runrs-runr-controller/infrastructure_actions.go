package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"sync/atomic"
	"time"

	"github.com/derDeno/runrs-runr/internal/host"
	"github.com/derDeno/runrs-runr/internal/pool"
	"github.com/derDeno/runrs-runr/internal/provider"
	"github.com/derDeno/runrs-runr/internal/provider/proxmox"
	"github.com/derDeno/runrs-runr/internal/scheduler"
)

type webGuest struct {
	node     string
	limits   provider.Lifecycle
	check    *templateCheck
	id, pool string
	local    bool
	listener *guestListener
	access   *guestAccess
	done     chan struct{}
	cancel   context.CancelFunc
	progress atomic.Value
	blocked  atomic.Bool
	bound    atomic.Bool
	seen     atomic.Int64
}

func (g *webGuest) finished() bool {
	select {
	case <-g.done:
		return true
	default:
		return false
	}
}

func (g *webGuest) status() string { s, _ := g.progress.Load().(string); return s }

func (m *managedServer) machineAction(ctx context.Context, name string, item pool.Config, op string) error {
	a := m.active.Load()
	if item.Kind != "proxmox" || a == nil || a.clones == nil {
		return errVMProvider
	}
	if g := m.guests[item.InstanceID]; g != nil && !g.finished() {
		if op == "cancel" {
			g.cancel()
			return nil
		}
		return errVMBusy
	}
	p := m.config.Providers[item.Connection.ID]
	if !p.matches(item) {
		return errVMProvider
	}
	policy, err := m.policy.Read(ctx)
	if err != nil {
		return errVMConflict
	}
	switch op {
	case "status":
	case "stop", "force-stop", "delete", "reconcile":
		if policy.ProviderRestoreLock {
			return errVMConflict
		}
	case "clone", "configure", "resize", "start", "run":
		n := m.nodeState(p)
		if n.Maintenance {
			return errNode
		}
		if op == "clone" || op == "start" {
			if n.Fresh && n.account(ctx, a.clones, p) != nil {
				return errNode
			}
			pending := n.StartingMiB
			if op == "clone" {
				pending = n.PendingMiB
			}
			if !n.allows(item.Resources.MemoryMiB + pending) {
				return errNode
			}
		}
		if m.scopeRecovering(item.Connection.ClusterScope) {
			return errVMConflict
		}
		enabled, explicit := policy.PilotEnabled[item.Installation]
		if (explicit && !enabled) || !item.Enabled || item.Draining || policy.StartsPaused || policy.ProviderRestoreLock || policy.Installation(item.Installation) != "active" {
			return errors.New("Enable the pool, installation and scheduling before starting.")
		}
		if err := m.config.routeAllowed(name, item); err != nil {
			return err
		}
	default:
		return errVMInvalid
	}
	cfg := p.plan(item)
	if item.Automatic {
		original, _ := m.config.Pools.Current(name)
		original, err = m.placementFor(ctx, a.clones, original, name, item.InstanceID)
		if err != nil || original.Connection.ID != p.Name {
			return errVMConflict
		}
		cfg, _, err = boundInstance(ctx, a.clones, p, name, original, item.InstanceID)
		if err != nil {
			return err
		}
	}
	cfg.beforeWrite = func() error {
		now, err := m.policy.Read(ctx)
		if err != nil || now.Revision != policy.Revision || now.ProviderRestoreLock {
			return errVMConflict
		}
		return nil
	}
	journal := *a.clones
	if op == "run" || op == "reconcile" {
		return m.webSession(ctx, a, journal, p, name, item, cfg, op)
	}
	c, err := p.client(m.data)
	if err != nil {
		return err
	}
	defer c.Close()
	revision := int64(len(m.config.Pools[name]))
	err = m.externalVMCall(func() error {
		_, opErr := executePilot(ctx, journal, c, cfg, m.data, op, item.Approval, name, revision, time.Duration(item.CloneSeconds)*time.Second)
		return opErr
	})
	if err != nil {
		return errors.New("VM operation incomplete. Refresh the instance and check its task before continuing.")
	}
	return nil
}

func (m *managedServer) webSession(ctx context.Context, a *managedRuntime, journal pool.Clones, p vmProvider, name string, item pool.Config, cfg pveConfig, op string) error {
	job, err := journal.Pilot(ctx, item.InstanceID)
	var plan proxmox.Preview
	if err != nil || job.Generation != 1 || job.RequestID != item.Approval || json.Unmarshal(job.Plan, &plan) != nil ||
		plan.Approval() != item.Approval || cfg.Target != plan.Target || cfg.Pilot != plan.Pilot ||
		job.UUID == "" || job.Digest == "" || job.Volume == "" {
		return errVMConflict
	}
	if pending, err := journal.PendingPilot(ctx, job, plan.Pilot.Lifecycle); err != nil || pending != nil {
		return errVMConflict
	}
	pinned := proxmox.Machine{UUID: job.UUID, Volume: job.Volume, Digest: job.Digest}
	n := scheduler.GuestConfig{Cache: m.config.guestCache(name), PoolLimit: item.MaxInstances, InstallationID: item.Installation, Profile: "vm-" + name,
		Budget: scheduler.Profile{CPUs: 1, Parallel: 1, MemoryBytes: 256 << 20,
			MinFreeBytes: 1 << 30},
		Manifest: host.GuestManifest{OS: "linux", Arch: p.Arch, RunnerVersion: p.RunnerVersion, AgentVersion: p.AgentVersion, RunnerDir: "/opt/runrs-runr/runner"}}
	if p.Manifest != nil {
		n.Manifest.Trust = p.Manifest.Trust
		n.Budget.MemoryBytes = uint64(max(256, p.Manifest.FreeRAMMiB)) << 20
		n.Budget.MinFreeBytes = uint64(p.Manifest.FreeMiB) << 20
	}
	if err := n.Validate(); err != nil {
		return errVMInvalid
	}
	gh, err := a.observer.Pilot([]int64{n.InstallationID}, []string{n.Profile})
	if err != nil {
		return errVMRoute
	}
	c, err := p.client(m.data)
	if err != nil {
		return err
	}
	if !c.Matches(plan) {
		c.Close()
		return errVMConflict
	}
	if op == "reconcile" {
		defer c.Close()
		if job.State != "stopped" {
			return errVMConflict
		}
		if _, err := c.VerifyAction(ctx, plan, pinned, "stop"); err != nil {
			return errVMCheck
		}
		pilot, err := scheduler.NewGuestPilot(journal.DB, m.policy, gh, n, host.GuestBinding{InstanceID: job.InstanceID, Generation: 1}, nil)
		if err != nil || pilot.ReconcileStopped(ctx) != nil {
			return errors.New("Registration still open. Check GitHub and reconcile again after 75 seconds.")
		}
		return nil
	}
	origin, err := url.Parse(m.config.AgentOrigin)
	if err != nil || origin.Hostname() == "" || job.State != "running" || job.Consumed {
		c.Close()
		return errVMConflict
	}
	if pending, e := pendingAccess(ctx, journal.DB, item.InstanceID); e != nil || pending {
		c.Close()
		return errVMBusy
	}
	var busy bool
	if err := journal.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM reservations WHERE phase!='closed' AND host=?)", "vm:"+item.InstanceID).Scan(&busy); err != nil || busy {
		c.Close()
		return errVMBusy
	}
	ca, err := host.ManagedAuthority(m.config.CACert, m.config.CAKey)
	if err != nil {
		c.Close()
		return errVMCheck
	}
	cert, err := ca.ServerTLS(origin.Hostname()).GetCertificate(nil)
	if err != nil {
		c.Close()
		return errVMCheck
	}
	cfg.Native = n
	cfg.Bootstrap.Listen = ":9443"
	background, cancel := context.WithTimeout(m.ctx, 6*time.Hour)
	g := &webGuest{node: p.nodeKey(), limits: item.Lifecycle, check: p.checkFor(item), listener: &m.guestPort, id: item.InstanceID, pool: name, cancel: cancel, done: make(chan struct{})}
	var manager *proxmox.Client
	if p.ACLTokenID != "" {
		manager, err = p.aclClient(m.data)
		if err != nil {
			cancel()
			c.Close()
			return err
		}
		acl, e := proxmox.NewGuestACL(manager, c, cfg.Target.VMID)
		if e != nil {
			cancel()
			c.Close()
			manager.Close()
			return errVMRole
		}
		g.access = &guestAccess{journal.DB, acl, p, plan}
	}
	g.progress.Store("Waiting for guest")
	if m.guests == nil {
		m.guests = map[string]*webGuest{}
	}
	m.guests[g.id] = g
	go func() {
		defer close(g.done)
		if manager != nil {
			defer manager.Close()
			defer func() { g.access = nil }()
		}
		defer cancel()
		defer c.Close()
		if err := nativeSession(background, journal, c, plan, pinned, job, cfg, m.data, *cert, a.observer, m.policy, gh, g); err != nil {
			g.progress.Store("Guest session ended. Check the VM and registration.")
		} else {
			g.progress.Store("Guest session complete")
		}
	}()
	return nil
}
