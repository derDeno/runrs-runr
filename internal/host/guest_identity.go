package host

import (
	"context"
	"errors"
	"time"

	"github.com/derDeno/runrs-runr/internal/bootstrap"
)

type GuestBinding struct {
	InstanceID                string
	Generation                int64
	PlanID, UUID, Fingerprint string
	VerifiedAt, ExpiresAt     time.Time
}

// Keep expired and revoked bindings as tombstones. A generation or key can
// never be enrolled again, even if the guest missed the HTTP response.
func (r *Registry) BindGuest(ctx context.Context, instance string, generation int64, plan string, id bootstrap.Identity, expiry time.Time) (GuestBinding, error) {
	now := time.Now().UTC()
	if instance == "" || generation < 1 || plan == "" || !id.Valid() || expiry.UnixMilli() <= now.UnixMilli() || expiry.After(now.Add(5*time.Minute)) {
		return GuestBinding{}, bootstrap.ErrIdentity
	}
	b := GuestBinding{instance, generation, plan, id.UUID, id.Fingerprint(), now, expiry.UTC()}
	res, err := r.db.ExecContext(ctx, `INSERT INTO guest_identities(instance_id,generation,plan_id,uuid,fingerprint,verified_at,expires_at)
 VALUES(?,?,?,?,?,?,?) ON CONFLICT DO NOTHING`, instance, generation, plan, b.UUID, b.Fingerprint, now.UnixMilli(), expiry.UnixMilli())
	if err != nil {
		return GuestBinding{}, err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return GuestBinding{}, errors.New("guest generation, UUID or key already used")
	}
	return b, nil
}

func (r *Registry) RevokeGuest(ctx context.Context, instance string, generation int64) error {
	_, err := r.db.ExecContext(ctx, "UPDATE guest_identities SET revoked=1 WHERE instance_id=? AND generation=?", instance, generation)
	return err
}

func (r *Registry) GuestActive(ctx context.Context, b GuestBinding) (bool, error) {
	var active bool
	now := time.Now().UnixMilli()
	err := r.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM guest_identities WHERE instance_id=? AND generation=? AND plan_id=? AND uuid=? AND fingerprint=? AND revoked=0 AND verified_at<=? AND expires_at>?)`, b.InstanceID, b.Generation, b.PlanID, b.UUID, b.Fingerprint, now, now).Scan(&active)
	return active, err
}
