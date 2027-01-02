package host

import (
	"bufio"
	"bytes"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"time"

	"github.com/derDeno/runrs-runr/internal/bootstrap"
)

// Empty is the original unprivileged class. A guest cannot request an upgrade.
type GuestTrust string

func (t GuestTrust) Valid() bool {
	return t == "" || t == "docker" || t == "sudo" || t == "docker-sudo"
}
func (t GuestTrust) Docker() bool { return t == "docker" || t == "docker-sudo" }
func (t GuestTrust) Sudo() bool   { return t == "sudo" || t == "docker-sudo" }
func (t GuestTrust) Matches(r GuestReport) bool {
	return t.Valid() && r.Manifest.Trust == t && r.Docker == t.Docker() && r.Sudo == t.Sudo()
}

// Never pass arbitrary environment variables, paths or POSIX TZ expressions.
func ValidGuestTimezone(name string) bool {
	if name == "" || name == "UTC" {
		return true
	}
	if len(name) > 80 || !strings.Contains(name, "/") || strings.HasPrefix(name, "/") || strings.Contains(name, "..") {
		return false
	}
	for _, ch := range name {
		if !(ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || strings.ContainsRune("/_+-", ch)) {
			return false
		}
	}
	_, err := time.LoadLocation(name)
	return err == nil
}

// Guest reports deliberately have no free-form diagnostic text.
type GuestManifest struct {
	Trust                                            GuestTrust `json:",omitempty"`
	OS, Arch, AgentVersion, RunnerVersion, RunnerDir string
}

// GuestCachePolicy applies only to public Playwright archives. An absent
// policy leaves the runner environment unchanged, including on older guests.
type GuestCachePolicy struct {
	Mode, Origin string
}

func (p GuestCachePolicy) Valid() bool {
	return p == (GuestCachePolicy{}) || (p.Mode == "preferred" || p.Mode == "required") && ValidCacheOrigin(p.Origin)
}

const (
	GuestInterrupted = "Playwright check interrupted"
	GuestMirror      = "Playwright cache verified"
	GuestUnavailable = "Playwright cache unreachable"
	GuestDisabled    = "Playwright source unavailable"
	GuestDenied      = "Playwright cache access denied"
	GuestTLS         = "Playwright certificate rejected"
	GuestTool        = "Playwright Node.js check failed"
	GuestInvalid     = "Unexpected Playwright cache response"
)

func (p GuestCachePolicy) Allows(result string) bool {
	return p.Mode != "" && p.Valid() && (result == GuestMirror || p.Mode == "preferred" && (result == GuestUnavailable || result == GuestDisabled))
}

// GuestChecks only selects fixed local checks. There are no controller-supplied
// command arguments, addresses or filesystem paths.
type GuestChecks struct {
	RootFS, Network, DHCP, GitHub bool
}

func (c GuestChecks) Valid() bool { return !c.DHCP || c.Network }

type GuestValidation struct {
	DiskBytes, OffsetBytes, PartitionBytes, FilesystemBytes uint64
	IP, MAC                                                 string
	DHCP, DNS, TLS                                          bool
}

// TemplateProbe is requested only before a reservation. The controller never
// supplies executable names or paths to the guest.
type TemplateProbe struct {
	Validation                                GuestValidation `json:",omitzero"`
	Timezone                                  string          `json:",omitempty"`
	Git, Curl, JQ, Tar, Unzip, Node, Writable bool
	AgentSHA256, RunnerSHA256                 string
	Unix                                      int64
}

// GuestDiagnostics is a closed set of observations. Never add arbitrary text,
// file paths, hashes of log lines or guest-supplied timestamps.
type GuestDiagnostics uint16

const (
	DiagChecked GuestDiagnostics = 1 << iota
	DiagFound
	DiagPartial
	DiagLaunch
	DiagDisk
	DiagMemory
	DiagDNS
	DiagTLS
	DiagAccess
	DiagTimeout
	DiagConnection
	DiagOther
	diagEnd
)

func (d GuestDiagnostics) Valid() bool {
	if d == 0 {
		return true
	}
	const fromLog = DiagDisk | DiagMemory | DiagDNS | DiagTLS | DiagAccess | DiagTimeout | DiagConnection | DiagOther
	return d < diagEnd && d&DiagChecked != 0 && (d&DiagFound != 0 || d&fromLog == 0)
}

type GuestReport struct {
	Diagnostics                 GuestDiagnostics `json:",omitempty"`
	Probe                       *TemplateProbe   `json:",omitempty"`
	CacheResult                 string           `json:",omitempty"`
	Manifest                    GuestManifest
	CPUs                        int
	FreeRAM, TotalRAM, FreeDisk uint64
	Sudo, Docker                bool
	ID, Phase                   string
	ExitCode                    int
}
type GuestReply struct {
	Checks     GuestChecks       `json:",omitzero"`
	Timezone   string            `json:",omitempty"`
	Probe      bool              `json:",omitempty"`
	ProbeDone  bool              `json:",omitempty"`
	Cache      *GuestCachePolicy `json:",omitempty"`
	Assignment *Assignment
	Finished   bool
}

type GuestStream struct {
	conn net.Conn
	in   *bufio.Reader
}

func NewGuestStream(c net.Conn) *GuestStream {
	return &GuestStream{c, bufio.NewReaderSize(c, 96<<10)}
}

func (s *GuestStream) diagnosticsEnabled() bool {
	c, ok := s.conn.(*tls.Conn)
	return ok && c.ConnectionState().NegotiatedProtocol == bootstrap.DiagnosticProtocol
}

func (s *GuestStream) Receive(dst any, timeout time.Duration) error {
	if err := s.conn.SetReadDeadline(time.Now().Add(timeout)); err != nil {
		return err
	}
	line, err := s.in.ReadSlice('\n')
	if err != nil {
		return errors.New("guest stream interrupted")
	}
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.DisallowUnknownFields()
	if dec.Decode(dst) != nil || dec.Decode(new(any)) != io.EOF {
		return errors.New("invalid guest frame")
	}
	if p, ok := dst.(*GuestReport); ok && p.Diagnostics != 0 && (!s.diagnosticsEnabled() || !p.Diagnostics.Valid() || p.ID == "" || p.Phase != Running && p.Phase != Exited) {
		return errors.New("unexpected guest diagnostics")
	}
	return nil
}

func (s *GuestStream) Send(v any) error {
	if err := s.conn.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return err
	}
	return json.NewEncoder(s.conn).Encode(v)
}
