package main

import (
	"context"
	"crypto/rand"
	"errors"
	"maps"
	"net/http"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/derDeno/runrs-runr/internal/pool"
	"github.com/derDeno/runrs-runr/internal/provider"
	"github.com/derDeno/runrs-runr/internal/provider/proxmox"
	"github.com/derDeno/runrs-runr/internal/scheduler"
	"github.com/derDeno/runrs-runr/internal/state"
	"github.com/derDeno/runrs-runr/internal/webui"
)

var (
	errVMProvider  = errors.New("Check and approve the current provider and template first.")
	errVMConflict  = errors.New("The provider, pool or instance has changed. Reload this page.")
	errVMInvalid   = errors.New("Check the placement, hardware, routing and pilot limits.")
	errVMBusy      = errors.New("Finish the current guest session and dispose of the VM before editing.")
	errSecretStore = errors.New("Provider secrets unavailable. Check RUNRS_PROVIDER_KEY_FILE and migrate legacy tokens with statectl.")
	errVMCheck     = errors.New("Proxmox verification failed. Check TLS, token, template, VMID and placement.")
	errVMRole      = errors.New("Check the ACL token and the dedicated RunrsGuestRead role.")
	errVMRights    = errors.New("The Proxmox token lacks required permissions.")
	errVMRoute     = errors.New("Choose a connected installation with a private runner group and a unique label.")
	vmSegment      = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9._-]{0,95}$")
)

// Only this projection can reach the browser. The token lives outside setup.db.
type vmDetails struct {
	Manifest                                            *templateManifest `json:",omitempty"`
	DiskSlot                                            string            `json:",omitempty"`
	Trial                                               *templateTrial    `json:",omitempty"`
	Remote                                              string            `json:",omitempty"`
	Kind                                                string            `json:",omitempty"`
	ACLTokenID                                          string
	Name, Endpoint, TokenID, Scope, Version             string
	Node, Storage, Bridge, ResourcePool                 string
	Arch, RunnerVersion, AgentVersion                   string
	VMID, LastVMID, TemplateID, VLAN, DiskGiB, Revision int
	Locked, Checked, Approved, CustomCA                 bool
	Permissions                                         []proxmox.Permission
	CheckedAt                                           string
	Digest                                              string
	TemplateGiB                                         int64
}

type vmProvider struct {
	RemotePin string `json:",omitempty"`
	vmDetails
	SecretRef, ACLSecretRef, CA string
	LocalRoot                   string `json:",omitempty"`
}

type vmInstance struct {
	AdmissionUntil                                                       int64
	AdmissionLimit                                                       string
	TemplateResult                                                       string
	TemplateCheckedAt                                                    int64
	TemplateTest                                                         bool
	CacheMode, CacheResult, CacheDecision, TemplateRevision              string
	CacheCheckedAt, PoolRevision                                         int64
	AccessPending                                                        bool
	Progress                                                             string
	CloneMS, StartMS, JITMS, DeleteMS, PendingMS                         *int64
	ID, Pool, Provider, Node, ExternalID, State, Task, Assignment, Phase string
	Generation, Job, Runner, Created, Seen                               int64
	Consumed, Pending                                                    bool
}

type vmView struct {
	Nodes            []nodeState
	NodeLimits       nodeLimits
	Diagnostics      *diagnosticView `json:",omitempty"`
	Monitoring       *monitorReport  `json:",omitempty"`
	Thresholds       monitorLimits
	LibvirtRemotes   map[string]string
	LibvirtAvailable bool
	Budgets, Usage   map[string]pool.Budget
	Recovery         map[string][]recoveryEntry
	Review           *restoreReview
	Retrying         []string
	Revision         int
	Providers        map[string]vmDetails
	Pools            map[string]pool.Config
	Versions         map[string]int
	Updates          map[string]poolUpdate
	Instances        []vmInstance

	RestoreLocked bool
}

func (m *managedServer) infrastructure(ctx context.Context) *vmView {
	v := &vmView{Revision: m.config.InfraRevision, Providers: map[string]vmDetails{}, Pools: map[string]pool.Config{}, Versions: map[string]int{}}
	v.Updates = maps.Clone(m.config.Updates)
	for id, u := range v.Updates {
		if u.Through > 0 {
			if a := m.active.Load(); a != nil && a.clones != nil {
				if err := a.clones.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM vm_instances WHERE pool_id=? AND pool_revision<=? AND state!='deleted'", id, u.Through).Scan(&u.Remaining); err != nil {
					u.Remaining = u.Initial
				}
				v.Updates[id] = u
			}
		}
	}
	v.Thresholds = defaultMonitorLimits()
	if m.config.Monitoring != nil {
		v.Thresholds = *m.config.Monitoring
	}
	v.LibvirtAvailable = localRoot() != ""
	v.LibvirtRemotes = map[string]string{}
	for name, r := range kvmRemotes() {
		v.LibvirtRemotes[name] = r.Node
	}
	v.Budgets = m.config.ClusterBudgets
	v.Usage = map[string]pool.Budget{}
	v.Recovery = maps.Clone(m.recovery)
	v.Review = m.review
	for name := range m.retries {
		v.Retrying = append(v.Retrying, name)
	}
	sort.Strings(v.Retrying)
	for name, p := range m.config.Providers {
		p.Trial = m.latestTrial(ctx, p)
		v.Providers[name] = p.vmDetails
		if a := m.active.Load(); a != nil && a.clones == nil {
			v.Usage[p.Scope] = pool.Budget{}
		}
	}
	for name, history := range m.config.Pools {
		v.Pools[name] = history[len(history)-1]
		v.Versions[name] = len(history)
	}
	policy, err := m.policy.Read(ctx)
	v.RestoreLocked = err != nil || policy.ProviderRestoreLock

	if a := m.active.Load(); a != nil && a.clones != nil {
		for _, p := range m.config.Providers {
			if _, ok := v.Usage[p.Scope]; ok {
				continue
			}
			used, e := a.clones.ClusterUsage(ctx, p.Scope)
			if e != nil {
				continue
			}
			v.Usage[p.Scope] = used
		}
		rows, err := a.clones.DB.QueryContext(ctx, `SELECT i.template_result,coalesce(i.template_checked_at,0),i.template_test,i.cache_mode,i.cache_result,i.cache_decision,coalesce(i.cache_checked_at,0),i.pool_revision,i.template_revision,i.instance_id,i.pool_id,i.provider_id,i.placement_id,i.node,i.external_id,i.state,i.generation,i.consumed_at IS NOT NULL,
 `+pool.PilotTimes+`,coalesce(i.last_seen,0),coalesce(op.action,''),op.request_id IS NOT NULL,coalesce(r.id,''),coalesce(r.phase,''),coalesce(r.runner_id,0),coalesce(r.actual_job,0),
 CASE WHEN o.result='verified' THEN o.finished_at-o.started_at END,
 (SELECT finished_at-started_at FROM vm_operations WHERE instance_id=i.instance_id AND action='pilot-start' AND result='verified' ORDER BY started_at DESC LIMIT 1),
 (SELECT min(CASE WHEN phase='registered' THEN at END)-min(CASE WHEN phase='requesting' THEN at END)
 FROM assignment_history WHERE assignment_id=r.id),
 (SELECT finished_at-started_at FROM vm_operations WHERE instance_id=i.instance_id AND action='pilot-delete' AND result='verified' ORDER BY started_at DESC LIMIT 1),
 max(0,?-op.started_at),EXISTS(SELECT 1 FROM vm_guest_access WHERE instance_id=i.instance_id)
 FROM vm_instances i JOIN vm_operations o ON i.instance_id=o.instance_id AND o.action IN ('clone','pilot-clone')
 LEFT JOIN vm_operations op ON op.instance_id=i.instance_id AND op.result IS NULL
 LEFT JOIN reservations r ON r.host='vm:'||i.instance_id AND r.generation=i.generation
 ORDER BY i.state='deleted',o.started_at DESC LIMIT 200`, time.Now().UnixMilli())
		if err != nil {
			v.RestoreLocked = true
			return v
		}
		defer rows.Close()
		for rows.Next() {
			var i vmInstance
			var placement string
			var prepared, started int64
			if rows.Scan(&i.TemplateResult, &i.TemplateCheckedAt, &i.TemplateTest, &i.CacheMode, &i.CacheResult, &i.CacheDecision, &i.CacheCheckedAt, &i.PoolRevision, &i.TemplateRevision, &i.ID, &i.Pool, &i.Provider, &placement, &i.Node, &i.ExternalID, &i.State, &i.Generation, &i.Consumed, &i.Created, &prepared, &started, &i.Seen, &i.Task, &i.Pending, &i.Assignment, &i.Phase, &i.Runner, &i.Job, &i.CloneMS, &i.StartMS, &i.JITMS, &i.DeleteMS, &i.PendingMS, &i.AccessPending) != nil {
				v.RestoreLocked = true
				break
			}
			if placement != "" {
				i.Provider = placement
			} else if current, ok := m.config.Pools.Revision(i.Pool, i.PoolRevision); ok && current.ManagedVM() && (current.InstanceID == i.ID || current.Automatic) {
				i.Provider = current.Connection.ID
			}
			if rev, ok := m.config.Pools.Revision(i.Pool, i.PoolRevision); ok && !i.Consumed && (i.State == "prepared" || i.State == "running" || i.State == "cloned" || i.State == "configured" || i.State == "cloning") {
				i.AdmissionUntil, i.AdmissionLimit = rev.Lifecycle.AdmissionDeadline(i.State, i.Created, prepared, started)
			}
			if g := m.guests[i.ID]; g != nil {
				i.Progress = g.status()
				i.Seen = max(i.Seen, g.seen.Load())
			}
			v.Instances = append(v.Instances, i)
		}
		if rows.Err() != nil {
			v.RestoreLocked = true
		}
	}
	return v
}

func (p vmProvider) matches(c pool.Config) bool {
	if !c.Resources.ValidHardware(c.Kind) {
		return false
	}
	if (p.Kind == "libvirt") != (c.Kind == "libvirt") {
		return false
	}
	if c.GuestTrust != p.guestTrust() || c.GuestTrust != "" && (!validHash(c.RepositoryKey) || !c.Automatic) {
		return false
	}
	if c.ManifestKey != p.manifestKey() || p.Manifest != nil && (!p.Manifest.valid(p.DiskGiB) || !p.Manifest.fits(c.Resources)) || c.TemplateTest && (p.Manifest == nil || !c.ValidLimits()) {
		return false
	}
	return p.Name == c.Connection.ID && p.Scope == c.Connection.ClusterScope && (p.Approved || c.TemplateTest) &&
		p.Checked && !p.Locked && p.Revision == c.ProviderRevision && p.Digest == c.TemplateRevision &&
		p.TemplateID == c.TemplateID && p.VMID == c.VMID && c.LastVMID() <= max(p.VMID, p.LastVMID) && p.Node == c.Node && p.Storage == c.Storage &&
		(p.Kind == "libvirt" || p.ResourcePool == c.ResourcePool) && p.Bridge == c.Resources.Network && p.VLAN == c.VLAN &&
		int64(c.Resources.DiskGiB) >= p.TemplateGiB && c.Resources.DiskGiB <= p.DiskGiB
}

func (p vmProvider) client(root string) (*proxmox.Client, error) {
	if !setupName.MatchString(strings.ToLower(p.SecretRef)) || filepath.Base(p.SecretRef) != p.SecretRef {
		return nil, errVMCheck
	}
	token, err := state.ProviderSecret(root, p.SecretRef)
	if err != nil {
		return nil, errSecretStore
	}
	c, err := proxmox.New(p.Endpoint, p.TokenID, token, byteOrNil(p.CA))
	if err != nil {
		return nil, errVMCheck
	}
	return c, nil
}

func (p vmProvider) aclClient(root string) (*proxmox.Client, error) {
	p.TokenID, p.SecretRef = p.ACLTokenID, p.ACLSecretRef
	return p.client(root)
}

func byteOrNil(s string) []byte {
	if s == "" {
		return nil
	}
	return []byte(s)
}

func (p vmProvider) plan(c pool.Config) pveConfig {
	last := p.VMID
	if c.Automatic {
		last = c.LastVMID()
	}
	return pveConfig{Target: proxmox.Target{Node: p.Node, Storage: p.Storage,
		Bridge: p.Bridge, Pool: p.ResourcePool, TemplateID: p.TemplateID, VMID: p.VMID,
		Sockets: c.Resources.Sockets, CPUModel: c.Resources.CPUModel, RequireFirewall: c.Resources.RequireFirewall, ReserveGiB: c.Resources.ReserveGiB,
		VLAN: p.VLAN, Cores: c.Resources.CPUs, MemoryMiB: c.Resources.MemoryMiB,
		DiskGiB: int64(c.Resources.DiskGiB)},
		Pilot: proxmox.Pilot{Lifecycle: c.Lifecycle, Owner: "runrs", InstanceID: c.InstanceID, FirstVMID: p.VMID, LastVMID: last, ClusterScope: p.Scope, TestedVersion: p.Version}}
}

// vmMu serializes infrastructure commands. Release the general configuration
// lock during network calls so that agent reports and other reads keep flowing.
func (m *managedServer) externalVMCall(work func() error) error {
	m.vmIO = true
	m.mu.Unlock()
	defer func() { m.mu.Lock(); m.vmIO = false }()
	return work()
}

func (m *managedServer) checkVM(ctx context.Context, p vmProvider, c pool.Config) (proxmox.Preview, error) {
	client, err := p.client(m.data)
	if err != nil {
		return proxmox.Preview{}, err
	}
	defer client.Close()
	cfg := p.plan(c)
	var plan proxmox.Preview
	var occupied bool
	if a := m.active.Load(); a != nil && a.clones != nil && (c.Automatic || c.InstanceID == "probe") {
		if err := a.clones.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM vm_instances WHERE cluster_scope=? AND node=? AND external_id=? AND state!='deleted')", p.Scope, p.Node, strconv.Itoa(p.VMID)).Scan(&occupied); err != nil {
			return plan, errVMCheck
		}
	}
	err = m.externalVMCall(func() error {
		if p.ACLTokenID != "" {
			manager, err := p.aclClient(m.data)
			if err != nil {
				return err
			}
			defer manager.Close()
			access, err := proxmox.NewGuestACL(manager, client, cfg.Target.VMID)
			if err != nil {
				return err
			}
			if err = access.CheckRole(ctx); err != nil {
				return errVMRole
			}
		}
		var checkErr error
		if occupied {
			plan, checkErr = client.PreviewReplacement(ctx, cfg.Target, cfg.Pilot)
		} else {
			plan, checkErr = client.Preview(ctx, cfg.Target, cfg.Pilot)
		}
		return checkErr
	})
	if errors.Is(err, errVMRole) {
		return plan, err
	}
	if errors.Is(err, provider.ErrPermission) {
		return plan, errVMRights
	}
	if errors.Is(err, provider.ErrCapacity) {
		return plan, errors.New("Insufficient free storage on the selected node.")
	}
	if err != nil {
		return plan, errVMCheck
	}
	return plan, nil
}

func numberField(r *http.Request, key string) int {
	n, err := strconv.Atoi(value(r, key))
	if err != nil {
		return -1
	}
	return n
}

func (m *managedServer) saveProvider(r *http.Request, next *managedConfig, name string) error {
	old := next.Providers[name]
	if old.Kind == "libvirt" || (value(r, "scope") == localScope || strings.HasPrefix(value(r, "scope"), remoteScopePrefix)) && old.Scope != value(r, "scope") {
		return errVMInvalid
	}
	p := vmProvider{vmDetails: vmDetails{Manifest: old.Manifest, Name: name, Endpoint: value(r, "endpoint"),
		TokenID: value(r, "token_id"), Scope: value(r, "scope"), Version: value(r, "pve_version"),
		Node: value(r, "node"), Storage: value(r, "storage"), ResourcePool: value(r, "resource_pool"),
		Bridge: value(r, "bridge"), VLAN: numberField(r, "vlan"), TemplateID: numberField(r, "template_id"),
		VMID: numberField(r, "vmid"), DiskGiB: numberField(r, "disk_limit"), Arch: value(r, "arch"),
		RunnerVersion: value(r, "runner_version"), AgentVersion: value(r, "agent_version"),
		Revision: old.Revision + 1}}
	for _, s := range []string{p.Scope, p.Node, p.Storage, p.ResourcePool, p.Bridge, p.Version, p.AgentVersion, p.RunnerVersion} {
		if !vmSegment.MatchString(s) {
			return errVMInvalid
		}
	}
	if value(r, "last_vmid") != "" {
		p.LastVMID = numberField(r, "last_vmid")
		if p.LastVMID < p.VMID || p.LastVMID > 999999999 || p.LastVMID-p.VMID >= 16 || (p.TemplateID >= p.VMID && p.TemplateID <= p.LastVMID) {
			return errVMInvalid
		}
	}
	if p.Manifest != nil && !p.Manifest.valid(p.DiskGiB) {
		return errManifest
	}
	if p.VMID < 100 || p.VMID > 999999999 || p.TemplateID < 100 || p.TemplateID > 999999999 ||
		p.TemplateID == p.VMID || p.VLAN < 0 || p.VLAN > 4094 || p.DiskGiB < 1 || p.DiskGiB > 65536 ||
		p.Arch != "amd64" && p.Arch != "arm64" {
		return errVMInvalid
	}
	if old.Name != "" && (old.Scope != p.Scope || old.Locked) {
		return errVMConflict
	}
	for poolName, history := range next.Pools {
		last := history[len(history)-1]
		if last.Uses(name) && (last.Enabled || last.Kind != "proxmox" || m.livePool(r.Context(), poolName)) {
			return errVMBusy
		}
	}
	p.CA = value(r, "ca")
	if p.CA == "" && value(r, "system_ca") != "yes" {
		p.CA = old.CA
	}
	if strings.Contains(p.CA, "PRIVATE KEY") {
		return errVMInvalid
	}
	p.CustomCA = p.CA != ""
	p.ACLTokenID = value(r, "acl_token_id")
	aclSecret := value(r, "acl_token")
	if p.ACLTokenID == p.TokenID || p.ACLTokenID == "" && aclSecret != "" {
		return errVMRole
	}
	if p.ACLTokenID != "" {
		if aclSecret == "" {
			if old.ACLSecretRef == "" || p.ACLTokenID != old.ACLTokenID || p.Endpoint != old.Endpoint || p.TokenID != old.TokenID || p.CA != old.CA {
				return errVMRole
			}
			p.ACLSecretRef = old.ACLSecretRef
		} else {
			c, err := proxmox.New(p.Endpoint, p.ACLTokenID, aclSecret, byteOrNil(p.CA))
			if err != nil {
				return errVMRole
			}
			c.Close()
		}
	}
	secret := value(r, "token")
	if secret == "" {
		if old.SecretRef == "" || p.Endpoint != old.Endpoint || p.TokenID != old.TokenID || p.CA != old.CA {
			return errors.New("Enter a new token when changing the endpoint, token ID or CA.")
		}
		p.SecretRef = old.SecretRef
		c, err := p.client(m.data)
		if err != nil {
			return err
		}
		c.Close()
	} else {
		c, err := proxmox.New(p.Endpoint, p.TokenID, secret, byteOrNil(p.CA))
		if err != nil {
			return errVMCheck
		}
		c.Close()
		p.SecretRef = rand.Text()
	}
	add := map[string]string{}
	if secret != "" {
		add[p.SecretRef] = secret
	}
	if aclSecret != "" {
		p.ACLSecretRef = rand.Text()
		add[p.ACLSecretRef] = aclSecret
	}
	if len(add) > 0 && state.UpdateSecrets(m.data, add) != nil {
		return errSecretStore
	}
	if next.Providers == nil {
		next.Providers = map[string]vmProvider{}
	}
	next.Providers[name] = p
	return nil
}

func (m *managedServer) discardProviderSecrets(drop, keep vmProvider) {
	var remove []string
	for _, ref := range []string{drop.SecretRef, drop.ACLSecretRef} {
		if ref != "" && ref != keep.SecretRef && ref != keep.ACLSecretRef {
			remove = append(remove, ref)
		}
	}
	if len(remove) > 0 && state.UpdateSecrets(m.data, nil, remove...) != nil && m.log != nil {
		m.log.Warn("could not retire unused provider secrets")
	}
}

func (m *managedServer) livePool(ctx context.Context, id string) bool {
	if id == "" {
		return false
	}
	a := m.active.Load()
	if a == nil || a.clones == nil {
		return true
	}
	var live bool
	err := a.clones.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM vm_instances WHERE pool_id=? AND state!='deleted')", id).Scan(&live)
	return err != nil || live
}

func (m *managedServer) saveWebPool(r *http.Request, next *managedConfig, name string) error {
	p := next.Providers[value(r, "provider")]
	old, exists := next.Pools.Current(name)
	rolling := value(r, "action") == "infra-update-preview"
	if rolling {
		if !exists || !old.Enabled || !old.Automatic || old.TemplateTest || next.Updates[name].Draft != nil || next.Updates[name].Through != 0 || !p.Checked || p.Locked {
			return errVMConflict
		}
		// Allow a checked successor to be staged. Activation always requires real approval.
		p.Approved = true
	} else if exists && (!old.ManagedVM() || (old.Kind == "libvirt") != (p.Kind == "libvirt") || old.Enabled || m.livePool(r.Context(), name)) {
		return errVMBusy
	}
	cfg := pool.Config{Version: 1, Kind: "proxmox", Connection: provider.Connection{ID: p.Name,
		ClusterScope: p.Scope}, Node: p.Node, Storage: p.Storage, ResourcePool: p.ResourcePool,
		TemplateRevision: p.Digest, ProviderRevision: p.Revision, TemplateID: p.TemplateID,
		VMID: p.VMID, VLAN: p.VLAN,
		Resources:    provider.Resources{Network: p.Bridge, CPUs: numberField(r, "cores"), MemoryMiB: numberField(r, "memory"), DiskGiB: numberField(r, "disk")},
		Installation: int64(numberField(r, "installation")), RunnerGroupID: int64(numberField(r, "group")),
		Label: value(r, "label"), MaxInstances: numberField(r, "max_instances"),
		MaxCreating: numberField(r, "max_creating"), MinReady: numberField(r, "min_ready"),
		CloneSeconds: numberField(r, "clone_seconds"), InstanceID: "vm-" + strings.ToLower(rand.Text())}
	if value(r, "sockets") != "" {
		cfg.Resources.Sockets = numberField(r, "sockets")
	}
	if value(r, "reserve_gib") != "" {
		cfg.Resources.ReserveGiB = numberField(r, "reserve_gib")
	}
	cfg.Resources.CPUModel = value(r, "cpu_model")
	cfg.Resources.RequireFirewall = value(r, "require_firewall") == "yes"
	if !cfg.Resources.ValidHardware(cfg.Kind) || value(r, "require_firewall") != "" && !cfg.Resources.RequireFirewall {
		return errVMInvalid
	}
	cfg.Automatic = value(r, "automatic") == "yes"
	l := &cfg.Lifecycle
	for key, dest := range map[string]*int{
		"ready_seconds": &l.Ready, "lifetime_seconds": &l.Lifetime,
		"boot_seconds": &l.Boot, "registration_seconds": &l.Registration,
		"pickup_seconds": &l.Pickup, "job_seconds": &l.Job,
		"abort_seconds": &l.Abort, "disposal_seconds": &l.Disposal,
	} {
		if value(r, key) != "" {
			*dest = numberField(r, key)
		}
	}
	cfg.GuestTrust = p.guestTrust()
	if value(r, "guest_rights") != cfg.GuestTrust {
		return errGuestTrust
	}
	if cfg.GuestTrust != "" {
		cfg.RepositoryKey = next.guestRepositories(cfg)
		if !next.trustedRoute(cfg) {
			return errGuestTrust
		}
	}
	cfg.ManifestKey = p.manifestKey()
	cfg.TemplateTest = value(r, "template_test") == "yes"
	if p.Manifest != nil && !p.Manifest.fits(cfg.Resources) {
		return errManifest
	}
	if r.PostForm.Has("template_test") && (!cfg.TemplateTest || p.Manifest == nil || p.Approved) {
		return errVMInvalid
	}
	if cfg.TemplateTest && p.Kind != "libvirt" && p.ACLTokenID == "" {
		return errVMRole
	}
	if value(r, "priority") != "" {
		cfg.Priority = numberField(r, "priority")
		if cfg.Priority < 0 || cfg.Priority > 100 {
			return errVMInvalid
		}
	}
	if cfg.Automatic {
		cfg.VMIDEnd = max(p.VMID, p.LastVMID)
		cfg.IdleSeconds = numberField(r, "idle_seconds")
	}
	if p.Kind == "libvirt" {
		cfg.Kind = "libvirt"
		cfg.ResourcePool = name
		cfg.InstanceID = ""
		if !strings.HasPrefix(cfg.Label, "rr-vm-") {
			return errVMRoute
		}
	}
	if rolling && (!cfg.Automatic || cfg.TemplateTest || cfg.Label != old.Label || cfg.Installation != old.Installation || cfg.RunnerGroupID != old.RunnerGroupID || cfg.GuestTrust != old.GuestTrust) {
		return errRollout
	}
	if !cfg.ValidTargetLimits() || value(r, "extra_providers") == "" && !cfg.ValidLimits() {
		return errVMInvalid
	}
	if !p.matches(cfg) {
		return errVMProvider
	}
	if !strings.HasPrefix(cfg.Label, "rr-") || !setupName.MatchString(cfg.Label) ||
		!setupName.MatchString("vm-"+name) || cfg.Resources.CPUs < 1 || cfg.Resources.CPUs > 256 ||
		cfg.Resources.MemoryMiB < 512 || cfg.Resources.MemoryMiB > 1048576 || cfg.CloneSeconds < 1 ||
		cfg.CloneSeconds > 3600 {
		return errVMInvalid
	}
	if err := next.routeAllowed(name, cfg); err != nil {
		return err
	}
	if cfg.Kind == "libvirt" {
		if _, err := m.checkLocal(r.Context(), p, name, cfg.Resources); err != nil {
			return err
		}
		cfg.Approval = localApproval(p, cfg)
	} else {
		plan, err := m.checkVM(r.Context(), p, cfg)
		if err != nil {
			return err
		}
		if plan.Template.Digest != p.Digest {
			return errVMProvider
		}
		cfg.Approval = plan.Approval()
	}
	if extra := value(r, "extra_providers"); extra != "" {
		if err := m.addTargets(r.Context(), next, name, &cfg, extra); err != nil {
			return err
		}
		if !cfg.ValidLimits() {
			return errVMInvalid
		}
		if err := next.routeAllowed(name, cfg); err != nil {
			return err
		}
	}
	if rolling {
		if samePoolPlan(old, cfg) {
			return errUnchanged
		}
		if !next.compatibleUpdate(old, cfg) {
			return errRollout
		}
		if err := (pool.Catalog{name: {cfg}}).Validate(); err != nil {
			return errVMInvalid
		}
		if next.Updates == nil {
			next.Updates = map[string]poolUpdate{}
		}
		next.Updates[name] = poolUpdate{Draft: &cfg}
		return nil
	}
	delete(next.Updates, name)
	if next.Pools == nil {
		next.Pools = pool.Catalog{}
	}
	next.Pools[name] = append(next.Pools[name], cfg)
	return nil
}

func (c managedConfig) routeAllowed(name string, cfg pool.Config) error {
	if !c.trustedRoute(cfg) {
		return errGuestTrust
	}
	for profile := range c.Profiles {
		if strings.EqualFold("rr-"+profile, cfg.Label) || "vm-"+name == profile {
			return errVMRoute
		}
	}
	for other, versions := range c.Pools {
		o := versions[len(versions)-1]
		if other == name {
			continue
		}
		// A paused one-shot test can hand its exact provider range to a
		// production pool. Activation still requires successful trial disposal
		// and approval. The test itself cannot restart over a production range.
		released := o.TemplateTest && !o.Enabled && !o.Draining && !cfg.TemplateTest && cfg.Uses(o.Connection.ID) && o.ProviderRevision == c.Providers[o.Connection.ID].Revision
		if old, ok := c.Pools.Revision(other, int64(c.Updates[other].Through)); ok && cfg.Overlaps(old) {
			return errVMRoute
		}
		if strings.EqualFold(o.Label, cfg.Label) || cfg.Overlaps(o) && !released {
			return errVMRoute
		}
	}
	for _, app := range c.Apps {
		for _, i := range app.Installations {
			if i.ID == cfg.Installation && i.ID > 0 && i.RunnerGroupID == cfg.RunnerGroupID && i.RunnerGroupID > 0 && len(i.Repositories) > 0 {
				return nil
			}
		}
	}
	return errVMRoute
}

func (m *managedServer) infrastructureChange(w http.ResponseWriter, r *http.Request) error {
	if !m.vmMu.TryLock() {
		return errVMBusy
	}
	defer m.vmMu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	action, name := value(r, "action"), value(r, "name")
	if action == "infra-inventory" {
		return m.providerInventory(w, r)
	}
	if action == "infra-ca" {
		w.Header().Set("Content-Type", "application/x-pem-file")
		w.Header().Set("Content-Disposition", `attachment; filename="bootstrap-ca.pem"`)
		_, err := w.Write(m.config.CACert)
		return err
	}
	if action == "infra-review" || action == "infra-release" {
		return m.reviewRestore(w, r, action)
	}
	if !setupName.MatchString(name) || numberField(r, "infra_revision") != m.config.InfraRevision {
		return errVMConflict
	}
	next, err := m.copyConfig(revision(r))
	if err != nil {
		return err
	}
	page := "providers"
	p := next.Providers[name]
	item, exists := next.Pools.Current(name)
	version := len(next.Pools[name])
	if strings.HasPrefix(action, "infra-provider") || action == "infra-budget" || action == "infra-maintain" || action == "infra-reopen" {
		version = p.Revision
	}
	if action == "infra-monitor" || action == "infra-retention" || action == "infra-node-limits" {
		version = 0
	}
	if numberField(r, "version") != version {
		return errVMConflict
	}
	allowed := " action name revision version infra_revision csrf "
	switch action {
	case "infra-provider-manifest":
		allowed += "root_fs network_check dhcp github_tls guest_cidr trust timezone free_ram min_cpu min_ram min_disk free_disk git curl jq tar unzip nodejs agent_sha256 runner_sha256 "
	case "infra-provider-libvirt":
		allowed += "remote node template sha256 bridge disk_limit runner_version agent_version "
	case "infra-provider":
		allowed += "endpoint token_id token acl_token_id acl_token scope pve_version node storage resource_pool bridge vlan template_id vmid last_vmid disk_limit arch runner_version agent_version ca system_ca "
	case "infra-retention":
		allowed += "days policy_revision "
	case "infra-node-limits":
		allowed += "cpu_percent reserve_mib require_fresh "
	case "infra-monitor":
		allowed += "wait clone boot jit job cleanup pending errors "
	case "infra-budget":
		allowed += "instances creating cpus memory disk ips "
	case "infra-preview", "infra-update-preview":
		allowed += "extra_providers ready_seconds lifetime_seconds boot_seconds registration_seconds pickup_seconds job_seconds abort_seconds disposal_seconds cpu_model sockets reserve_gib require_firewall guest_rights template_test priority provider installation group label cores memory disk max_instances max_creating min_ready automatic idle_seconds clone_seconds "
	case "infra-machine":
		allowed += "operation instance "
	}
	for key, vals := range r.PostForm {
		if key == "" || strings.ContainsAny(key, " \t\r\n") || !strings.Contains(allowed, " "+key+" ") || len(vals) != 1 {
			return errVMInvalid
		}
	}
	stateOnly := false
	if (action == "infra-provider" || action == "infra-provider-libvirt") && p.Name != "" && next.Maintenance[p.nodeKey()] {
		return errNode
	}
	if action == "infra-provider" || action == "infra-provider-libvirt" || action == "infra-provider-manifest" {
		for id := range next.Updates {
			if draft := next.Updates[id].Draft; draft != nil && draft.Uses(name) {
				return errVMBusy
			}
			if next.retiring(id, name) {
				return errVMBusy
			}
		}
		if p.Name == "" || action == "infra-provider-manifest" {
			stateOnly = true
		}
	}
	switch action {
	case "infra-retention":
		a := m.active.Load()
		if name != "diagnostics" || a == nil || a.clones == nil || a.clones.DB == nil {
			return errVMConflict
		}
		policy, e := m.policy.Read(r.Context())
		if e != nil || policy.ProviderRestoreLock {
			return errVMConflict
		}
		if e = scheduler.SetDiagnosticDays(r.Context(), a.clones.DB, numberField(r, "days"), numberField(r, "policy_revision"), time.Now()); e != nil {
			return e
		}
		webui.Navigate(w, "/admin/configuration?section=infrastructure&tab=diagnostics&notice=saved")
		return nil
	case "infra-node-limits", "infra-maintain", "infra-reopen":
		page = "nodes"
		stateOnly = true
		policy, e := m.policy.Read(r.Context())
		if e != nil || policy.ProviderRestoreLock {
			return errVMConflict
		}
		if action == "infra-node-limits" {
			limits := nodeLimits{CPUPercent: numberField(r, "cpu_percent"), ReserveMiB: numberField(r, "reserve_mib"), RequireFresh: value(r, "require_fresh") == "yes"}
			if name != "nodes" || !limits.valid() || r.PostForm.Has("require_fresh") && !limits.RequireFresh {
				return errNodeLimits
			}
			next.NodeLimits = &limits
		} else {
			if p.Name == "" || next.Maintenance[p.nodeKey()] == (action == "infra-maintain") {
				return errVMConflict
			}
			if next.Maintenance == nil {
				next.Maintenance = map[string]bool{}
			}
			if action == "infra-maintain" {
				next.Maintenance[p.nodeKey()] = true
			} else {
				delete(next.Maintenance, p.nodeKey())
			}
		}
	case "infra-monitor":
		limits := monitorLimits{
			Wait: numberField(r, "wait"), Clone: numberField(r, "clone"), Boot: numberField(r, "boot"),
			JIT: numberField(r, "jit"), Job: numberField(r, "job"), Cleanup: numberField(r, "cleanup"),
			Pending: numberField(r, "pending"), Errors: numberField(r, "errors"),
		}
		if name != "monitoring" || !limits.valid() {
			return errMonitorLimits
		}
		next.Monitoring = &limits
		page = "monitoring"
		stateOnly = true
	case "infra-budget":
		if p.Name == "" {
			return errVMInvalid
		}
		b := pool.Budget{Instances: numberField(r, "instances"), Creating: numberField(r, "creating"), CPUs: numberField(r, "cpus"), MemoryMiB: numberField(r, "memory"), DiskGiB: numberField(r, "disk"), IPs: numberField(r, "ips")}
		if !b.Valid() {
			return errVMInvalid
		}
		if next.ClusterBudgets == nil {
			next.ClusterBudgets = map[string]pool.Budget{}
		}
		next.ClusterBudgets[p.Scope] = b
		page = "budgets"
	case "infra-provider-libvirt":
		err = m.saveLocal(r, &next, name)
	case "infra-provider":
		err = m.saveProvider(r, &next, name)
	case "infra-provider-manifest":
		page = "templates"
		err = m.saveManifest(r, &next, p)
	case "infra-provider-check", "infra-provider-approve":
		if p.Name == "" || p.Locked {
			return errVMProvider
		}
		if action == "infra-provider-approve" && !p.Checked {
			return errVMProvider
		}
		if p.Kind == "libvirt" {
			size, e := m.checkLocal(r.Context(), p, "", provider.Resources{CPUs: 1, MemoryMiB: 512, DiskGiB: p.DiskGiB, Network: p.Bridge})
			if e != nil {
				return e
			}
			p.TemplateGiB = size
			p.DiskSlot = "vda"
		} else {
			plan, checkErr := m.checkVM(r.Context(), p, pool.Config{InstanceID: "probe", Resources: provider.Resources{DiskGiB: p.DiskGiB}})
			if checkErr != nil {
				return checkErr
			}
			if p.Checked && p.Digest != plan.Template.Digest {
				return errors.New("Template changed. Save the provider again and repeat verification.")
			}
			p.DiskSlot = plan.Template.DiskSlot
			p.Permissions = plan.Permissions
			p.Digest = plan.Template.Digest
			p.TemplateGiB = (plan.Template.DiskBytes + (1 << 30) - 1) >> 30
		}
		p.Checked = true
		p.CheckedAt = time.Now().UTC().Format(time.RFC3339)
		if action == "infra-provider-approve" {
			if p.Manifest != nil {
				trial := m.latestTrial(r.Context(), p)
				if trial == nil || trial.State != "deleted" || trial.Result != "Passed" {
					return errTrial
				}
			}
			p.Approved = true
		}
		next.Providers[name] = p
		stateOnly = true
		if action == "infra-provider-approve" {
			for id, u := range next.Updates {
				if u.Follow && u.Draft != nil && u.Draft.Connection.ID == name {
					if err := m.beginUpdate(r.Context(), &next, id); err != nil {
						return err
					}
				}
			}
		}
		page = "templates"
	case "infra-provider-lock", "infra-provider-unlock":
		if p.Name == "" || p.Locked == (action == "infra-provider-lock") {
			return errVMConflict
		}
		p.Locked = !p.Locked
		next.Providers[name] = p
		for id, history := range next.Pools {
			pool := history[len(history)-1]
			if draft := next.Updates[id].Draft; draft != nil && draft.Uses(name) {
				delete(next.Updates, id)
			}
			if pool.ManagedVM() && (pool.Uses(name) || next.retiring(id, name)) && pool.Enabled {
				if next.Updates[id].Draft != nil {
					delete(next.Updates, id)
				}
				pool.Enabled = false
				next.Pools[id] = append(history, pool)
			}
		}
		stateOnly = true
	case "infra-rollout", "infra-follow", "infra-discard-update":
		page = "pools"
		stateOnly = true
		update := next.Updates[name]
		if update.Draft == nil || !item.Enabled {
			return errVMConflict
		}
		switch action {
		case "infra-discard-update":
			delete(next.Updates, name)
		case "infra-follow":
			q := next.Providers[update.Draft.Connection.ID]
			if q.Approved || !q.Checked || q.Locked || q.Revision != update.Draft.ProviderRevision || update.Follow {
				return errVMConflict
			}
			update.Follow = true
			next.Updates[name] = update
		case "infra-rollout":
			err = m.beginUpdate(r.Context(), &next, name)
		}
	case "infra-preview", "infra-update-preview":
		stateOnly = action == "infra-update-preview"
		page = "pools"
		err = m.saveWebPool(r, &next, name)
	case "infra-activate", "infra-pause", "infra-drain":
		page = "pools"
		if !exists || !item.ManagedVM() {
			return errVMConflict
		}
		if action == "infra-activate" {
			if item.Enabled {
				return errVMConflict
			}
			if item.TemplateTest && m.livePool(r.Context(), name) {
				return errVMBusy
			}
			if !next.matchesTargets(item) {
				return errVMProvider
			}
			if err := next.routeAllowed(name, item); err != nil {
				return err
			}
			policy, err := m.policy.Read(r.Context())
			if err != nil || policy.ProviderRestoreLock || policy.Installation(item.Installation) != "active" {
				return errVMRoute
			}
			if enabled, explicit := policy.PilotEnabled[item.Installation]; explicit && !enabled {
				return errVMRoute
			}
			active := m.active.Load()
			if active == nil || active.observer == nil {
				return errVMRoute
			}
			gh, err := active.observer.Pilot([]int64{item.Installation}, []string{"vm-" + name})
			if err != nil || m.externalVMCall(func() error { return gh.VerifyGroup(r.Context(), item.Installation) }) != nil {
				return errVMRoute
			}
			for _, item := range item.Targets() {
				target := next.Providers[item.Connection.ID]
				if item.Kind == "libvirt" {
					if item.Approval != localApproval(target, item) {
						return errVMConflict
					}
					if _, err := m.checkLocal(r.Context(), target, name, item.Resources); err != nil {
						return err
					}
				} else if !m.livePool(r.Context(), name) {
					plan, err := m.checkVM(r.Context(), target, item)
					if err != nil {
						return err
					}
					if plan.Approval() != item.Approval {
						return errVMConflict
					}
				}
			}
		} else if !item.Enabled && !item.Draining && action != "infra-drain" {
			return errVMConflict
		}
		if next.Updates[name].Draft != nil {
			delete(next.Updates, name)
		}
		item.Enabled = action == "infra-activate"
		item.Draining = action == "infra-drain"
		next.Pools[name] = append(next.Pools[name], item)
		stateOnly = true
	case "infra-machine":
		if item.Kind == "libvirt" {
			g := m.guests[value(r, "instance")]
			if value(r, "operation") != "cancel" || g == nil || g.pool != name || g.finished() {
				return errVMConflict
			}
			g.cancel()
			webui.Navigate(w, "/admin/configuration?section=infrastructure&tab=instances&notice=saved")
			return nil
		}
		if item.Automatic {
			if item.Draining && value(r, "operation") != "cancel" {
				return errVMConflict
			}
			if value(r, "operation") == "clone" || (item.Enabled || m.scaling[name]) && value(r, "operation") != "cancel" {
				return errVMConflict
			}
			a := m.active.Load()
			if a == nil || a.clones == nil {
				return errVMConflict
			}
			item, err = m.placementFor(r.Context(), a.clones, item, name, value(r, "instance"))
			if err != nil {
				return err
			}
			_, item, err = boundInstance(r.Context(), a.clones, next.Providers[item.Connection.ID], name, item, value(r, "instance"))
			if err != nil {
				return err
			}
		}
		if !exists || item.Kind != "proxmox" || item.InstanceID != value(r, "instance") {
			return errVMConflict
		}
		if err := m.machineAction(r.Context(), name, item, value(r, "operation")); err != nil {
			return err
		}
		webui.Navigate(w, "/admin/configuration?section=infrastructure&tab=instances&notice=saved")
		return nil
	default:
		return errVMInvalid
	}
	if err != nil {
		return err
	}
	// Cache configuration can be saved while a provider call is in flight.
	if m.revision != revision(r) {
		return errVMConflict
	}
	next.InfraRevision++
	if stateOnly {
		// State transitions never change credentials, labels or the simulator catalog.
		// In particular, pausing cannot wait for an active assignment to finish.
		err = m.savePoolState(r.Context(), next)
	} else {
		err = m.apply(r.Context(), next, action)
	}
	if action == "infra-provider" {
		if err != nil {
			m.discardProviderSecrets(next.Providers[name], p)
		} else {
			m.discardProviderSecrets(p, next.Providers[name])
		}
	}
	if err != nil {
		return err
	}
	webui.Navigate(w, "/admin/configuration?section=infrastructure&tab="+page+"&notice=saved")
	return nil
}
