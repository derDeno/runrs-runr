package main

import (
	"context"
	"errors"
	"math"
	"sort"
	"sync"
	"time"

	"github.com/derDeno/runrs-runr/internal/pool"
	"github.com/derDeno/runrs-runr/internal/provider"
	"github.com/derDeno/runrs-runr/internal/provider/libvirt"
)

const nodeInterval = 10 * time.Second
const nodeTTL = 3 * nodeInterval

var errNode = errors.New("Node unavailable for new work. Check maintenance, load and memory reserves.")
var errNodeLimits = errors.New("Choose a CPU threshold from 1 to 100 percent and a memory reserve from 0 to 1048576 MiB.")

type nodeLimits struct {
	CPUPercent, ReserveMiB int
	RequireFresh           bool
}

func (l nodeLimits) valid() bool {
	return l.CPUPercent >= 1 && l.CPUPercent <= 100 && l.ReserveMiB >= 0 && l.ReserveMiB <= 1048576
}
func (c managedConfig) limits() nodeLimits {
	if c.NodeLimits != nil {
		return *c.NodeLimits
	}
	return nodeLimits{CPUPercent: 100}
}

// PVE aliases share a cluster/node. KVM scopes already identify one physical
// host, regardless of the display name chosen for a local template.
func (p vmProvider) nodeKey() string {
	if p.Kind == "libvirt" {
		return p.Scope + "/"
	}
	return p.Scope + "/" + p.Node
}

type nodeSample struct {
	Load     provider.NodeLoad
	At       time.Time
	Source   string
	Revision int
}

func (p vmProvider) measure(ctx context.Context, m *managedServer) (provider.NodeLoad, error) {
	if p.Kind != "libvirt" {
		client, err := p.client(m.data)
		if err != nil {
			return provider.NodeLoad{}, err
		}
		defer client.Close()
		return client.NodeLoad(ctx, p.Node)
	}
	if !p.validKVM() {
		return provider.NodeLoad{}, errLocalCheck
	}
	if p.Remote == "" {
		return m.localNodeLoad(ctx)
	}
	target := kvmRemotes()[p.Remote]
	if target.pin != p.RemotePin {
		return provider.NodeLoad{}, errLocalCheck
	}
	r, err := target.invoke(ctx, helperRequest{Action: "load", Machine: libvirt.Config{Directory: p.LocalRoot}})
	if err != nil || r.Load == nil || !r.Load.Valid() {
		return provider.NodeLoad{}, errLocalCheck
	}
	return *r.Load, nil
}

func (m *managedServer) localNodeLoad(ctx context.Context) (provider.NodeLoad, error) {
	if m.kvmLoad != nil {
		return m.kvmLoad(ctx)
	}
	return libvirt.NodeLoad(ctx)
}

func (m *managedServer) watchNodes(ctx context.Context) {
	ticker := time.NewTicker(nodeInterval)
	defer ticker.Stop()
	for {
		m.sampleNodes(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// No provider I/O under the configuration lock. A stale response cannot
// populate the cache after a connection edit or a provider lock.
func (m *managedServer) sampleNodes(ctx context.Context) {
	m.mu.RLock()
	groups := map[string][]vmProvider{}
	for _, p := range m.config.Providers {
		if p.Checked && !p.Locked {
			groups[p.nodeKey()] = append(groups[p.nodeKey()], p)
		}
	}
	m.mu.RUnlock()
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for key, group := range groups {
		if ctx.Err() != nil {
			break
		}
		sem <- struct{}{}
		wg.Go(func() {
			defer func() { <-sem }()
			sort.Slice(group, func(i, j int) bool { return group[i].Name < group[j].Name })
			work, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			for _, p := range group {
				if work.Err() != nil {
					return
				}
				at := time.Now()
				load, err := p.measure(work, m)
				if err != nil || !load.Valid() {
					continue
				}
				m.mu.Lock()
				current := m.config.Providers[p.Name]
				if current.Checked && !current.Locked && current.Revision == p.Revision && current.nodeKey() == key {
					if m.samples == nil {
						m.samples = map[string]nodeSample{}
					}
					m.samples[key] = nodeSample{load, at, p.Name, p.Revision}
				}
				m.mu.Unlock()
				return
			}
		})
	}
	wg.Wait()
}

type nodeState struct {
	Provider                      string
	Maintenance, Fresh            bool
	At                            int64
	Load                          provider.NodeLoad
	Booked                        pool.Budget
	PendingMiB, StartingMiB, Busy int
	limits                        nodeLimits
}

// Caller holds m.mu. Use the same snapshot for presentation and admission.
func (m *managedServer) nodeState(p vmProvider) nodeState {
	key := p.nodeKey()
	n := nodeState{Provider: p.Name, Maintenance: m.config.Maintenance[key], limits: m.config.limits()}
	s := m.samples[key]
	source := m.config.Providers[s.Source]
	if source.Checked && !source.Locked && source.Revision == s.Revision && source.nodeKey() == key && s.Load.Valid() {
		n.Load = s.Load
		n.At = s.At.UnixMilli()
		n.Fresh = time.Since(s.At) >= 0 && time.Since(s.At) < nodeTTL
	}
	return n
}

// Include cold bookings and starts newer than the sample. Older running
// machines are already part of host utilization.
func (n *nodeState) account(ctx context.Context, j *pool.Clones, p vmProvider) error {
	rows, err := j.DB.QueryContext(ctx, `SELECT i.state,o.clone_plan,
 EXISTS(SELECT 1 FROM reservations WHERE host='vm:'||i.instance_id AND phase!='closed'),
 EXISTS(SELECT 1 FROM vm_operations WHERE instance_id=i.instance_id AND action='pilot-start' AND (finished_at IS NULL OR finished_at>=?))
 FROM vm_instances i JOIN vm_operations o USING(instance_id,generation)
 WHERE o.action='pilot-clone' AND i.cluster_scope=? AND (? OR i.node=?) AND i.state!='deleted'`, n.At, p.Scope, p.Kind == "libvirt", p.Node)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var state string
		var raw []byte
		var busy, recent bool
		if err := rows.Scan(&state, &raw, &busy, &recent); err != nil {
			return err
		}
		r, err := pool.PlannedResources(raw)
		if err != nil {
			return err
		}
		n.Booked.Instances++
		n.Booked.CPUs += r.CPUs
		n.Booked.MemoryMiB += r.MemoryMiB
		n.Booked.DiskGiB += r.DiskGiB
		if busy {
			n.Busy++
		}
		if recent {
			n.StartingMiB += r.MemoryMiB
		}
		if state != "running" || recent {
			n.PendingMiB += r.MemoryMiB
		}
	}
	return rows.Err()
}
func (n nodeState) allows(memory int) bool {
	if n.Maintenance {
		return false
	}
	if !n.Fresh {
		return !n.limits.RequireFresh
	}
	return n.Load.CPUPercent < float64(n.limits.CPUPercent) && n.Load.FreeMiB >= memory+n.limits.ReserveMiB
}
func (n nodeState) slots(r provider.Resources, count int) int {
	if !n.allows(r.MemoryMiB + n.PendingMiB) {
		return 0
	}
	if !n.Fresh {
		return count
	}
	return min(count, (n.Load.FreeMiB-n.PendingMiB-n.limits.ReserveMiB)/r.MemoryMiB)
}
func (n nodeState) score(r provider.Resources, planned int) float64 {
	if !n.Fresh {
		return math.Inf(1)
	}
	cpu := math.Max(n.Load.CPUPercent/100, float64(n.Booked.CPUs+(planned+1)*r.CPUs)/float64(n.Load.CPUs))
	ram := float64(n.Load.TotalMiB-n.Load.FreeMiB+n.PendingMiB+(planned+1)*r.MemoryMiB) / float64(n.Load.TotalMiB)
	return math.Max(cpu, ram) + 0.25*math.Min(cpu, ram)
}

func (m *managedServer) nodes(ctx context.Context) []nodeState {
	seen := map[string]bool{}
	var out []nodeState
	var names []string
	for id := range m.config.Providers {
		names = append(names, id)
	}
	sort.Strings(names)
	for _, id := range names {
		p := m.config.Providers[id]
		if seen[p.nodeKey()] {
			continue
		}
		seen[p.nodeKey()] = true
		n := m.nodeState(p)
		if a := m.active.Load(); a != nil && a.clones != nil {
			if err := n.account(ctx, a.clones, p); err != nil {
				n.Booked.Instances = -1
			}
		}
		out = append(out, n)
	}
	return out
}

func (w *realPool) guardNew(ctx context.Context) error {
	if err := w.guard(ctx); err != nil {
		return err
	}
	w.m.mu.RLock()
	defer w.m.mu.RUnlock()
	if !w.m.nodeState(w.p).allows(w.item.Resources.MemoryMiB) {
		return errNode
	}
	return nil
}
