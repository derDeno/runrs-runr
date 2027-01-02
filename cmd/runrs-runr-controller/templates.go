package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"sort"
	"strings"
	"time"

	"github.com/derDeno/runrs-runr/internal/host"
	"github.com/derDeno/runrs-runr/internal/pool"
	"github.com/derDeno/runrs-runr/internal/provider"
)

var errGuestTrust = errors.New("Check the guest trust class, label and approved repositories. Preview the pool again.")
var errManifest = errors.New("Check the template requirements, binary checksums and disk limit.")
var errTrial = errors.New("Run a template test and wait for a successful check and verified deletion before approval.")

type templateManifest struct {
	Checks                            host.GuestChecks `json:",omitzero"`
	GuestCIDR                         string           `json:",omitempty"`
	Trust                             host.GuestTrust  `json:",omitempty"`
	FreeRAMMiB                        int              `json:",omitempty"`
	Timezone                          string           `json:",omitempty"`
	CPUs, MemoryMiB, DiskGiB, FreeMiB int
	Git, Curl, JQ, Tar, Unzip, Node   bool
	AgentSHA256, RunnerSHA256         string
}

func validHash(s string) bool {
	_, err := hex.DecodeString(s)
	return err == nil && len(s) == 64 && s == strings.ToLower(s)
}
func (m templateManifest) valid(limit int) bool {
	if !m.Checks.Valid() {
		return false
	}
	if m.GuestCIDR != "" {
		prefix, err := netip.ParsePrefix(m.GuestCIDR)
		if !m.Checks.Network || err != nil || prefix != prefix.Masked() || prefix.Addr().Is4In6() {
			return false
		}
	}
	if !m.Trust.Valid() || !host.ValidGuestTimezone(m.Timezone) || m.FreeRAMMiB != 0 && (m.FreeRAMMiB < 256 || m.FreeRAMMiB >= m.MemoryMiB) {
		return false
	}
	return m.CPUs >= 1 && m.CPUs <= 256 && m.MemoryMiB >= 512 && m.MemoryMiB <= 1048576 && m.DiskGiB >= 2 && m.DiskGiB <= limit && m.FreeMiB >= 1024 && m.FreeMiB < m.DiskGiB*1024 && (m.AgentSHA256 == "" || validHash(m.AgentSHA256)) && (m.RunnerSHA256 == "" || validHash(m.RunnerSHA256))
}
func (m templateManifest) fits(r provider.Resources) bool {
	return r.CPUs >= m.CPUs && r.MemoryMiB >= m.MemoryMiB && r.DiskGiB >= m.DiskGiB
}

func (p vmProvider) manifestKey() string {
	if p.Manifest == nil || !p.Checked {
		return ""
	}
	// Exclude status, ACLs, transient observations and secrets from the revision.
	raw, _ := json.Marshal([]any{1, p.Name, p.Revision, p.Scope, p.Endpoint, p.Node, p.Storage, p.LocalRoot, p.Bridge, p.VLAN, p.RemotePin, p.Kind, p.TemplateID, p.Digest, p.DiskSlot, p.TemplateGiB, p.Arch, p.AgentVersion, p.RunnerVersion, p.Manifest})
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

func (m *managedServer) saveManifest(r *http.Request, next *managedConfig, p vmProvider) error {
	if p.Name == "" || p.Locked {
		return errVMConflict
	}
	for name, history := range next.Pools {
		item := history[len(history)-1]
		if item.Connection.ID == p.Name && (item.Enabled || item.Draining || m.livePool(r.Context(), name)) {
			return errVMBusy
		}
	}
	for _, key := range []string{"root_fs", "network_check", "dhcp", "github_tls", "git", "curl", "jq", "tar", "unzip", "nodejs"} {
		if r.PostForm.Has(key) && value(r, key) != "yes" {
			return errManifest
		}
	}
	spec := templateManifest{CPUs: numberField(r, "min_cpu"), MemoryMiB: numberField(r, "min_ram"), DiskGiB: numberField(r, "min_disk"), FreeMiB: numberField(r, "free_disk"),
		Git: value(r, "git") == "yes", Curl: value(r, "curl") == "yes", JQ: value(r, "jq") == "yes", Tar: value(r, "tar") == "yes", Unzip: value(r, "unzip") == "yes", Node: value(r, "nodejs") == "yes",
		AgentSHA256: strings.ToLower(value(r, "agent_sha256")), RunnerSHA256: strings.ToLower(value(r, "runner_sha256"))}
	spec.Checks = host.GuestChecks{RootFS: value(r, "root_fs") == "yes", Network: value(r, "network_check") == "yes", DHCP: value(r, "dhcp") == "yes", GitHub: value(r, "github_tls") == "yes"}
	spec.GuestCIDR = value(r, "guest_cidr")
	spec.Trust = host.GuestTrust(value(r, "trust"))
	spec.Timezone = value(r, "timezone")
	if r.PostForm.Has("free_ram") {
		spec.FreeRAMMiB = numberField(r, "free_ram")
		if spec.FreeRAMMiB < 256 {
			return errManifest
		}
	}
	if !spec.Trust.Valid() {
		return errGuestTrust
	}
	if !spec.valid(p.DiskGiB) {
		return errManifest
	}
	p.Manifest = &spec
	p.Revision++
	p.Checked, p.Approved, p.CheckedAt = false, false, ""
	p.Permissions = nil
	next.Providers[p.Name] = p
	return nil
}

type templateCheck struct {
	DiskGiB     int
	ExpectedMAC string
	Key         string
	Spec        templateManifest
	Test        bool
}

func (p vmProvider) checkFor(item pool.Config) *templateCheck {
	if p.Manifest == nil {
		return nil
	}
	return &templateCheck{Key: item.ManifestKey, Spec: *p.Manifest, Test: item.TemplateTest, DiskGiB: item.Resources.DiskGiB}
}

func (c templateCheck) evaluate(r host.GuestReport, want host.GuestManifest, now time.Time) string {
	p := r.Probe
	m := c.Spec
	switch {
	case p == nil || r.ID != "" || r.Phase != "" || r.ExitCode != 0 || r.CacheResult != "" || r.Manifest != want:
		return "Guest manifest mismatch"
	case m.Trust != want.Trust || !m.Trust.Matches(r):
		return "Unexpected guest privileges"
	case p.Timezone != m.Timezone:
		return "Guest timezone mismatch"
	case !p.Writable:
		return "Runner directory is not writable"
	case p.Unix < now.Unix()-120 || p.Unix > now.Unix()+120:
		return "Guest clock differs by more than two minutes"
	case r.CPUs < m.CPUs || r.FreeRAM < uint64(max(256, m.FreeRAMMiB))<<20 || r.FreeRAM > r.TotalRAM || r.FreeDisk < uint64(m.FreeMiB)<<20:
		return "Insufficient guest resources"
	case !validHash(p.AgentSHA256) || !validHash(p.RunnerSHA256) || m.AgentSHA256 != "" && m.AgentSHA256 != p.AgentSHA256 || m.RunnerSHA256 != "" && m.RunnerSHA256 != p.RunnerSHA256:
		return "Binary checksum mismatch"
	case m.Git && !p.Git:
		return "Missing Git"
	case m.Curl && !p.Curl:
		return "Missing curl"
	case m.JQ && !p.JQ:
		return "Missing jq"
	case m.Tar && !p.Tar:
		return "Missing tar"
	case m.Unzip && !p.Unzip:
		return "Missing unzip"
	case m.Node && !p.Node:
		return "Missing Node.js"
	}
	return c.validateSystem(p.Validation)
}

func (c templateCheck) validateSystem(v host.GuestValidation) string {
	checks := c.Spec.Checks
	if checks.RootFS {
		if c.DiskGiB < 2 || v.DiskBytes != uint64(c.DiskGiB)<<30 {
			return "Guest system disk size mismatch"
		}
		if v.OffsetBytes == 0 || v.OffsetBytes >= v.DiskBytes || v.PartitionBytes > v.DiskBytes-v.OffsetBytes || v.DiskBytes-v.OffsetBytes-v.PartitionBytes > 16<<20 {
			return "Root partition did not grow"
		}
		if v.PartitionBytes < 1<<30 || v.FilesystemBytes > v.PartitionBytes || v.PartitionBytes-v.FilesystemBytes >= 65536 {
			return "Root filesystem did not grow"
		}
	}
	if checks.Network {
		ip, err := netip.ParseAddr(v.IP)
		if err != nil || !ip.IsGlobalUnicast() || ip.Is4In6() || ip.Zone() != "" {
			return "Invalid guest address"
		}
		if c.Spec.GuestCIDR != "" {
			prefix, err := netip.ParsePrefix(c.Spec.GuestCIDR)
			if err != nil || !prefix.Contains(ip) {
				return "Guest address outside approved network"
			}
		}
		mac, err := net.ParseMAC(v.MAC)
		if err != nil || len(mac) != 6 || mac[0]&1 != 0 || mac.String() == "00:00:00:00:00:00" || mac.String() != c.ExpectedMAC {
			return "Guest MAC does not match provider"
		}
		if checks.DHCP && !v.DHCP {
			return "DHCP address not confirmed"
		}
	}
	if checks.GitHub {
		if !v.DNS {
			return "GitHub name resolution failed"
		}
		if !v.TLS {
			return "GitHub TLS connection failed"
		}
	}
	return "Passed"
}

type templateMetrics struct {
	DiskMiB, PartitionMiB, FilesystemMiB uint64
	Network, DHCP, DNS, TLS              bool
	Docker, Sudo                         bool
	Timezone                             string `json:",omitempty"`
	FreeRAMMiB                           uint64
	CPUs                                 int
	RAMMiB, FreeMiB                      uint64
	Tools                                []string
}

func observedTemplate(r host.GuestReport) templateMetrics {
	var out templateMetrics
	if p := r.Probe; p != nil {
		v := p.Validation
		out.DiskMiB, out.PartitionMiB, out.FilesystemMiB = v.DiskBytes>>20, v.PartitionBytes>>20, v.FilesystemBytes>>20
		out.DHCP, out.DNS, out.TLS = v.DHCP, v.DNS, v.TLS
		out.Docker, out.Sudo = r.Docker, r.Sudo
		if host.ValidGuestTimezone(p.Timezone) {
			out.Timezone = p.Timezone
		}
		out.FreeRAMMiB = r.FreeRAM >> 20
		out.CPUs = r.CPUs
		out.RAMMiB = r.TotalRAM >> 20
		out.FreeMiB = r.FreeDisk >> 20
		for _, tool := range []struct {
			name  string
			found bool
		}{{"Git", p.Git}, {"curl", p.Curl}, {"jq", p.JQ}, {"tar", p.Tar}, {"unzip", p.Unzip}, {"Node.js", p.Node}} {
			if tool.found {
				out.Tools = append(out.Tools, tool.name)
			}
		}
	}
	return out
}

// Only controller-defined results reach the journal. Keep the trial on the
// authenticated guest channel and never enter the scheduler on this path.
func (c templateCheck) run(ctx context.Context, s *host.GuestStream, db *sql.DB, job pool.PilotClone, want host.GuestManifest) error {
	var initial, r host.GuestReport
	result := "Template probe interrupted"
	if s.Receive(&initial, 15*time.Second) == nil {
		switch {
		case c.Spec.Trust != want.Trust || !c.Spec.Trust.Matches(initial):
			result = "Unexpected guest privileges"
		case initial.Manifest != want || initial.ID != "" || initial.Phase != "" || initial.Probe != nil || initial.CacheResult != "" || initial.ExitCode != 0:
			result = "Guest manifest mismatch"
		case s.Send(host.GuestReply{Probe: true, Timezone: c.Spec.Timezone, Checks: c.Spec.Checks}) == nil && s.Receive(&r, 30*time.Second) == nil:
			result = c.evaluate(r, want, time.Now())
		}
	}
	if err := c.record(ctx, db, job, r, result); err != nil {
		return err
	}
	if c.Test {
		return s.Send(host.GuestReply{ProbeDone: true})
	}
	return s.Send(host.GuestReply{})
}

func (c templateCheck) record(ctx context.Context, db *sql.DB, job pool.PilotClone, r host.GuestReport, result string) error {
	measured := observedTemplate(r)
	macKey := ""
	if result == "Passed" && c.Spec.Checks.Network {
		measured.Network = true
		macKey = fmt.Sprintf("%x", sha256.Sum256([]byte(c.ExpectedMAC)))
	}
	metrics, _ := json.Marshal(measured)
	write, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	record := func() (int64, error) {
		res, err := db.ExecContext(write, `UPDATE vm_instances SET guest_mac_hash=?,template_metrics=?,manifest_key=?,template_result=?,template_checked_at=? WHERE instance_id=? AND generation=? AND state='running' AND consumed_at IS NULL AND template_test=? AND (manifest_key=? OR manifest_key='' AND template_test=0) AND template_result='' AND NOT EXISTS(SELECT 1 FROM vm_guest_access WHERE instance_id=vm_instances.instance_id)
AND (?='' OR NOT EXISTS(SELECT 1 FROM vm_instances WHERE state!='deleted' AND guest_mac_hash!='' AND guest_mac_hash=?))`, macKey, string(metrics), c.Key, result, time.Now().UnixMilli(), job.InstanceID, job.Generation, c.Test, c.Key, macKey, macKey)
		if err != nil {
			return 0, err
		}
		return res.RowsAffected()
	}
	// Claim the MAC in the same statement as the successful probe. An
	// unresolved or quarantined VM keeps its claim until verified deletion.
	n, err := record()
	if err == nil && n == 0 && macKey != "" {
		macKey, result = "", "Guest MAC already in use"
		measured.Network = false
		metrics, _ = json.Marshal(measured)
		n, err = record()
	}
	if err != nil {
		return err
	}
	if n != 1 || result != "Passed" {
		return errManifest
	}
	return nil
}

type templateTrial struct {
	Metrics                       templateMetrics
	Instance, Pool, State, Result string
	CheckedAt                     int64
}

func (m *managedServer) latestTrial(ctx context.Context, p vmProvider) *templateTrial {
	a := m.active.Load()
	key := p.manifestKey()
	if a == nil || a.clones == nil || key == "" {
		return nil
	}
	var t templateTrial
	var raw string
	if a.clones.DB.QueryRowContext(ctx, `SELECT template_metrics,instance_id,pool_id,state,template_result,coalesce(template_checked_at,0) FROM vm_instances WHERE template_test=1 AND manifest_key=? ORDER BY state!='deleted' DESC,rowid DESC LIMIT 1`, key).Scan(&raw, &t.Instance, &t.Pool, &t.State, &t.Result, &t.CheckedAt) != nil || json.Unmarshal([]byte(raw), &t.Metrics) != nil {
		return nil
	}
	return &t
}

func (p vmProvider) guestTrust() string {
	if p.Manifest == nil {
		return ""
	}
	return string(p.Manifest.Trust)
}

// GitHub may pick any queued job for the group. Pin the entire repository
// selection, independent of ordering, even if a repository is currently paused.
func (c managedConfig) guestRepositories(item pool.Config) string {
	for _, app := range c.Apps {
		for _, i := range app.Installations {
			if i.ID != item.Installation || i.RunnerGroupID != item.RunnerGroupID || len(i.Repositories) == 0 {
				continue
			}
			ids := make([]int64, 0, len(i.Repositories))
			for _, repo := range i.Repositories {
				ids = append(ids, repo.ID)
			}
			sort.Slice(ids, func(a, b int) bool { return ids[a] < ids[b] })
			raw, _ := json.Marshal([]any{i.ID, i.Organization, i.RunnerGroupID, ids})
			return fmt.Sprintf("%x", sha256.Sum256(raw))
		}
	}
	return ""
}

func (c managedConfig) trustedRoute(item pool.Config) bool {
	if item.GuestTrust == "" {
		return item.RepositoryKey == ""
	}
	prefix := "rr-vm-" + item.GuestTrust + "-"
	if !host.GuestTrust(item.GuestTrust).Valid() || !item.Automatic || !strings.HasPrefix(item.Label, prefix) || len(item.Label) <= len(prefix) || item.RepositoryKey == "" || item.RepositoryKey != c.guestRepositories(item) {
		return false
	}
	for _, history := range c.Pools {
		for _, old := range history {
			if strings.EqualFold(old.Label, item.Label) && old.GuestTrust != item.GuestTrust {
				return false
			}
		}
	}
	return true
}
