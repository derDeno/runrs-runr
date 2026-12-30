package host

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"database/sql"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/derDeno/runrs-runr/internal/sqlite"
)

//go:embed hosts.sql
var hostsSchema string

type Registry struct{ db *sql.DB }

func OpenRegistry(ctx context.Context, path string) (*Registry, error) {
	db, err := sqlite.Open(ctx, path, hostsSchema)
	if err != nil {
		return nil, err
	}
	return &Registry{db}, nil
}

func (r *Registry) Close() error { return r.db.Close() }

func (r *Registry) InvalidateReports(ctx context.Context) error {
	_, err := r.db.ExecContext(ctx, `UPDATE hosts SET report = NULL, last_seen = NULL, code_hash = NULL,
		deadline = CASE WHEN serial = '' THEN 0 ELSE deadline END`)
	return err
}

const InvitationLifetime = 15 * time.Minute

func (r *Registry) Invite(ctx context.Context, name string) (string, error) {
	if !identifier.MatchString(name) {
		return "", errors.New("invalid host name")
	}
	code := base64.RawURLEncoding.EncodeToString(randBytes())
	hash := sha256.Sum256([]byte(code))
	res, err := r.db.ExecContext(ctx, `
		INSERT INTO hosts(name, code_hash, deadline) VALUES (?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET generation = hosts.generation + 1,
			code_hash = excluded.code_hash, deadline = excluded.deadline, csr = NULL,
			approved = 0, revoked = 0, serial = '', previous_serial = '', certificate = '', report = NULL, last_seen = NULL
		WHERE hosts.revoked = 1 OR (hosts.serial = '' AND hosts.deadline <= ?)`,
		name, hash[:], time.Now().Add(InvitationLifetime).Unix(), time.Now().Unix())
	if err := affected(res, err, "host already registered or has an active invitation"); err != nil {
		return "", err
	}
	return code, nil
}

// InvitationActive checks that an installer still belongs to an unused,
// unexpired invitation, even if an administrator has since re-invited the host.
func (r *Registry) InvitationActive(ctx context.Context, code string) bool {
	hash := sha256.Sum256([]byte(code))
	var active bool
	err := r.db.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM hosts WHERE code_hash = ? AND revoked = 0 AND csr IS NULL AND deadline > ?
	)`, hash[:], time.Now().Unix()).Scan(&active)
	return err == nil && active
}

// EnrolledKey identifies the current enrollment across certificate renewals.
// A missing, pending or revoked host has no active key.
func (r *Registry) EnrolledKey(ctx context.Context, name string) (string, int64, error) {
	var key []byte
	var generation int64
	err := r.db.QueryRowContext(ctx, `SELECT csr, generation FROM hosts
		WHERE name = ? AND revoked = 0 AND serial != '' AND csr IS NOT NULL`, name).Scan(&key, &generation)
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, nil
	}
	if err != nil {
		return "", 0, err
	}
	return keyFingerprint(key), generation, nil
}

func randBytes() []byte {
	value := make([]byte, 32)
	rand.Read(value)
	return value
}

func (r *Registry) Approve(ctx context.Context, name, fingerprint string) error {
	var key []byte
	err := r.db.QueryRowContext(ctx, `SELECT csr FROM hosts WHERE name = ? AND revoked = 0
		AND csr IS NOT NULL AND deadline > ?`, name, time.Now().Unix()).Scan(&key)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && keyFingerprint(key) != fingerprint) {
		return errors.New("host has no pending enrollment with that fingerprint")
	}
	if err != nil {
		return err
	}
	res, err := r.db.ExecContext(ctx, `UPDATE hosts SET approved = 1
		WHERE name = ? AND revoked = 0 AND csr = ? AND deadline > ?`, name, key, time.Now().Unix())
	return affected(res, err, "host has no pending enrollment")
}

func (r *Registry) Revoke(ctx context.Context, name string) error {
	res, err := r.db.ExecContext(ctx, "UPDATE hosts SET revoked = 1, code_hash = NULL WHERE name = ?", name)
	return affected(res, err, "unknown host")
}

type HostRecord struct {
	Name        string    `json:"name"`
	Enrollment  string    `json:"enrollment"`
	Expires     string    `json:"enrollment_expires,omitempty"`
	Fingerprint string    `json:"key_sha256,omitempty"`
	LastSeen    string    `json:"last_seen,omitempty"`
	Poll        *Poll     `json:"report,omitempty"`
	SeenAt      time.Time `json:"-"`
	Generation  int64     `json:"-"`
}

func (h HostRecord) hasReport() bool {
	return h.Enrollment == "enrolled" && h.Generation > 0 && h.Poll != nil &&
		h.Poll.Version == Version && !h.SeenAt.IsZero()
}

// UpgradePlatform identifies legacy agents that need the one-time command.
func (h HostRecord) UpgradePlatform(now time.Time, timeout time.Duration) string {
	if !h.ReportFresh(now, timeout) || h.Fingerprint == "" || h.Poll.UpdatePlatform() != "" {
		return ""
	}
	return h.Poll.AgentPlatform()
}

// ReportFresh uses the controller's receipt time, independent of the agent's clock.
func (h HostRecord) ReportFresh(now time.Time, timeout time.Duration) bool {
	return h.hasReport() && now.Sub(h.SeenAt) <= timeout
}

// OfflineSince is known only when a valid report has timed out.
func (h HostRecord) OfflineSince(now time.Time, timeout time.Duration) string {
	if !h.hasReport() || now.Sub(h.SeenAt) <= timeout {
		return ""
	}
	return h.SeenAt.Add(timeout).UTC().Format(time.RFC3339)
}

func (r *Registry) List(ctx context.Context) ([]HostRecord, error) {
	rows, err := r.db.QueryContext(ctx, "SELECT name, csr, approved, revoked, serial, report, last_seen, deadline, generation FROM hosts ORDER BY name")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []HostRecord
	for rows.Next() {
		var item HostRecord
		var key, report []byte
		var approved, revoked bool
		var serial string
		var last sql.NullInt64
		var deadline int64
		if err := rows.Scan(&item.Name, &key, &approved, &revoked, &serial, &report, &last, &deadline, &item.Generation); err != nil {
			return nil, err
		}
		switch {
		case revoked:
			item.Enrollment = "revoked"
		case serial != "":
			item.Enrollment = "enrolled"
		case deadline <= time.Now().Unix():
			item.Enrollment = "expired"
		case approved:
			item.Enrollment = "approved"
		case len(key) > 0:
			item.Enrollment = "pending approval"
		default:
			item.Enrollment = "invited"
		}
		if item.Enrollment == "invited" || item.Enrollment == "pending approval" {
			item.Expires = time.Unix(deadline, 0).UTC().Format(time.RFC3339)
		}
		if len(key) > 0 {
			item.Fingerprint = keyFingerprint(key)
		}
		if last.Valid {
			item.SeenAt = time.Unix(last.Int64, 0).UTC()
			item.LastSeen = item.SeenAt.Format(time.RFC3339)
			item.Poll = new(Poll)
			if err := json.Unmarshal(report, item.Poll); err != nil {
				return nil, err
			}
		}
		result = append(result, item)
	}
	return result, rows.Err()
}

func affected(res sql.Result, err error, missing string) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return errors.New(missing)
	}
	return err
}

type Controller struct {
	registry     *Registry
	authority    *Authority
	mu           sync.Mutex
	commands     map[string][]pendingAssignment
	updates      map[string]*pendingUpdate
	now          func() time.Time
	startAllowed func(context.Context, int64) bool
	cacheRules   func(context.Context, string) (CacheRules, error)
}

func (c *Controller) SetStartGate(gate func(context.Context, int64) bool) {
	c.startAllowed = gate
}

func (c *Controller) SetCacheRules(rules func(context.Context, string) (CacheRules, error)) {
	c.cacheRules = rules
}

type pendingAssignment struct {
	assignment Assignment
	generation int64
}

func NewController(registry *Registry, authority *Authority) *Controller {
	return &Controller{registry: registry, authority: authority, commands: make(map[string][]pendingAssignment),
		updates: make(map[string]*pendingUpdate), now: time.Now}
}

func (c *Controller) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/enroll", c.enroll)
	mux.HandleFunc("POST /v1/renew", c.renew)
	mux.HandleFunc("POST /v2/poll", c.poll)
	return mux
}

// Dispatch queues an in-memory command for the next authenticated poll. A
// future scheduler owns reservations and supplies the JIT configuration.
func (c *Controller) Dispatch(ctx context.Context, name string, assignment Assignment) error {
	return c.setCommand(ctx, name, 0, assignment)
}

func (c *Controller) Command(ctx context.Context, name string, generation int64, assignment Assignment) error {
	if generation <= 0 {
		return errors.New("host generation required")
	}
	return c.setCommand(ctx, name, generation, assignment)
}

func (c *Controller) setCommand(ctx context.Context, name string, generation int64, assignment Assignment) error {
	if !identifier.MatchString(name) || !validAssignment(assignment) {
		return errors.New("invalid assignment")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	var current int64
	if err := c.registry.db.QueryRowContext(ctx, `SELECT generation FROM hosts
		WHERE name = ? AND revoked = 0 AND last_seen IS NOT NULL AND serial != ''`, name).Scan(&current); err != nil {
		return err
	}
	if generation != 0 && current != generation {
		return errors.New("host enrollment has changed")
	}
	queue := c.commands[name]
	if len(queue) > 0 && queue[0].generation != current {
		queue = nil
	}
	for i, pending := range queue {
		if generation == 0 {
			return errors.New("host already has an undelivered assignment")
		}
		if pending.assignment.ID == assignment.ID {
			if pending.assignment.Profile != assignment.Profile {
				return errors.New("assignment profile changed")
			}
			queue[i].assignment = assignment
			return nil
		}
	}
	if len(queue) >= MaxRunnerSlots {
		return errors.New("host command queue is full")
	}
	c.commands[name] = append(queue, pendingAssignment{assignment, current})
	return nil
}

func (c *Controller) Clear(name, id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	queue := slices.DeleteFunc(c.commands[name], func(p pendingAssignment) bool {
		return p.assignment.ID == id
	})
	if len(queue) == 0 {
		delete(c.commands, name)
	} else {
		c.commands[name] = queue
	}
}

type enrollment struct {
	Code string `json:"code"`
	CSR  []byte `json:"csr"`
}

type identity struct {
	Name        string `json:"name"`
	Certificate string `json:"certificate"`
}

func peer(r *http.Request) *x509.Certificate {
	if r.TLS != nil && len(r.TLS.VerifiedChains) > 0 && len(r.TLS.PeerCertificates) > 0 {
		return r.TLS.PeerCertificates[0]
	}
	return nil
}

func validAssignment(a Assignment) bool {
	if !identifier.MatchString(a.ID) || !identifier.MatchString(a.Profile) {
		return false
	}
	switch a.action() {
	case Prepare, Cancel, Stop:
		return a.JIT == ""
	case Start:
	default:
		return false
	}
	if len(a.JIT) == 0 || len(a.JIT) > 64<<10 {
		return false
	}
	_, err := base64.StdEncoding.Strict().DecodeString(a.JIT)
	// DecodeString ignores ASCII line breaks. The Runner bootstrap is line based.
	return err == nil && !containsNewline(a.JIT)
}

func (c *Controller) enroll(w http.ResponseWriter, r *http.Request) {
	var request enrollment
	if decode(w, r, &request, 8<<10) != nil || len(request.Code) != 43 {
		http.Error(w, "invalid enrollment request", http.StatusBadRequest)
		return
	}
	csr, err := x509.ParseCertificateRequest(request.CSR)
	if err != nil || csr.CheckSignature() != nil {
		http.Error(w, "invalid certificate request", http.StatusBadRequest)
		return
	}
	reply, status, err := c.exchange(r.Context(), request.Code, csr)
	if err != nil {
		http.Error(w, "enrollment unavailable", http.StatusServiceUnavailable)
		return
	}
	send(w, status, reply)
}

func (c *Controller) exchange(ctx context.Context, code string, csr *x509.CertificateRequest) (identity, int, error) {
	hash := sha256.Sum256([]byte(code))
	tx, err := c.registry.db.BeginTx(ctx, nil)
	if err != nil {
		return identity{}, 0, err
	}
	defer tx.Rollback()
	var reply identity
	var key []byte
	var approved bool
	err = tx.QueryRowContext(ctx, "SELECT name, csr, approved, certificate FROM hosts WHERE code_hash = ? AND revoked = 0 AND deadline > ?",
		hash[:], c.now().Unix()).Scan(&reply.Name, &key, &approved, &reply.Certificate)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && len(key) > 0 && string(key) != string(csr.RawSubjectPublicKeyInfo)) {
		return identity{}, http.StatusForbidden, nil
	}
	if err != nil {
		return identity{}, 0, err
	}
	if !approved {
		if len(key) == 0 {
			if _, err := tx.ExecContext(ctx, "UPDATE hosts SET csr = ? WHERE name = ?", csr.RawSubjectPublicKeyInfo, reply.Name); err != nil {
				return identity{}, 0, err
			}
		}
		return reply, http.StatusAccepted, tx.Commit()
	}
	if reply.Certificate == "" {
		serial, certificate, err := c.authority.issue(reply.Name, csr.PublicKey, c.now())
		if err != nil {
			return identity{}, 0, err
		}
		reply.Certificate = certificate
		if _, err := tx.ExecContext(ctx, "UPDATE hosts SET serial = ?, certificate = ? WHERE name = ?", serial, certificate, reply.Name); err != nil {
			return identity{}, 0, err
		}
	}
	return reply, http.StatusOK, tx.Commit()
}

func (c *Controller) renew(w http.ResponseWriter, r *http.Request) {
	cert := peer(r)
	if cert == nil {
		http.Error(w, "host certificate required", http.StatusForbidden)
		return
	}
	reply, err := c.rotate(r.Context(), cert)
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "unknown or revoked host", http.StatusForbidden)
		return
	}
	if err != nil {
		http.Error(w, "renewal unavailable", http.StatusServiceUnavailable)
		return
	}
	send(w, http.StatusOK, reply)
}

func (c *Controller) rotate(ctx context.Context, cert *x509.Certificate) (identity, error) {
	reply := identity{Name: cert.Subject.CommonName}
	tx, err := c.registry.db.BeginTx(ctx, nil)
	if err != nil {
		return reply, err
	}
	defer tx.Rollback()
	var serial string
	used := cert.SerialNumber.String()
	err = tx.QueryRowContext(ctx, `SELECT serial, certificate FROM hosts
		WHERE name = ? AND revoked = 0 AND (serial = ? OR previous_serial = ?)`, reply.Name, used, used).Scan(&serial, &reply.Certificate)
	if err != nil {
		return reply, err
	}
	if serial == used && !cert.NotAfter.After(c.now().Add(renewBefore)) {
		next, renewed, err := c.authority.issue(reply.Name, cert.PublicKey, c.now())
		if err != nil {
			return reply, err
		}
		reply.Certificate = renewed
		if _, err := tx.ExecContext(ctx, `UPDATE hosts SET serial = ?, previous_serial = ?, certificate = ? WHERE name = ?`,
			next, serial, renewed, reply.Name); err != nil {
			return reply, err
		}
	}
	return reply, tx.Commit()
}

func (c *Controller) poll(w http.ResponseWriter, r *http.Request) {
	cert := peer(r)
	if cert == nil {
		http.Error(w, "host certificate required", http.StatusForbidden)
		return
	}
	var report Poll
	if decode(w, r, &report, 1<<20) != nil || !report.valid() {
		http.Error(w, "invalid host protocol version or report", http.StatusBadRequest)
		return
	}
	report.Inventory = readInventory(r.Header.Get(inventoryHeader))
	name := cert.Subject.CommonName
	data, _ := json.Marshal(report)
	var generation int64
	err := c.registry.db.QueryRowContext(r.Context(), `
		UPDATE hosts SET report = ?, last_seen = ?, code_hash = NULL
		WHERE name = ? AND serial = ? AND revoked = 0 RETURNING generation`,
		data, c.now().Unix(), name, cert.SerialNumber.String()).Scan(&generation)
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "unknown or revoked host", http.StatusForbidden)
		return
	}
	if err != nil {
		http.Error(w, "host registry unavailable", http.StatusServiceUnavailable)
		return
	}
	reply := Reply{Version: Version}
	if c.cacheRules != nil {
		rules, err := c.cacheRules(r.Context(), name)
		if err != nil {
			http.Error(w, "cache policy unavailable", http.StatusServiceUnavailable)
			return
		}
		reply.Cache = &rules
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	queue := slices.DeleteFunc(c.commands[name], func(pending pendingAssignment) bool {
		if pending.generation != generation {
			return true
		}
		for _, status := range report.Statuses {
			if status.ID == pending.assignment.ID && status.Profile == pending.assignment.Profile &&
				acknowledges(pending.assignment.action(), status.Phase) {
				return true
			}
		}
		return pending.assignment.action() == Start && c.startAllowed != nil &&
			!c.startAllowed(r.Context(), pending.assignment.PolicyRevision)
	})
	if len(queue) == 0 {
		delete(c.commands, name)
		reply.Update = c.pollUpdate(name, generation, report)
	} else {
		// v2 delivers one command per poll. Alternate retries so a delayed
		// acknowledgement cannot hold up the other runner.
		first := queue[0]
		copy(queue, queue[1:])
		queue[len(queue)-1] = first
		c.commands[name] = queue
		reply.Assignment = &queue[len(queue)-1].assignment
	}
	send(w, http.StatusOK, reply)
}

func acknowledges(action, phase string) bool {
	switch action {
	case Prepare:
		return true
	case Cancel, Stop:
		return phase == Cleaned || phase == Rejected || phase == Exited
	default:
		return phase != Prepared
	}
}
