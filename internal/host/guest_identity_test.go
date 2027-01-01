package host

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/derDeno/runrs-runr/internal/bootstrap/guest"
)

func TestGuestBindingScopeAndReplay(t *testing.T) {
	ctx := t.Context()
	registry, err := OpenRegistry(ctx, filepath.Join(t.TempDir(), "hosts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer registry.Close()
	a, _, err := guest.New("aaaaaaaa-2222-3333-4444-555555555555")
	if err != nil {
		t.Fatal(err)
	}
	b, _, err := guest.New("bbbbbbbb-2222-3333-4444-555555555555")
	if err != nil {
		t.Fatal(err)
	}
	for _, expiry := range []time.Time{time.Now().Add(-time.Minute), time.Now().Add(time.Hour)} {
		if _, err := registry.BindGuest(ctx, "vm", 1, "plan", a, expiry); err == nil {
			t.Fatal("invalid expiry accepted")
		}
	}
	expiry := time.Now().Add(time.Minute)
	binding, err := registry.BindGuest(ctx, "vm", 1, "plan", a, expiry)
	if err != nil {
		t.Fatal(err)
	}
	binding.Generation++
	if active, err := registry.GuestActive(ctx, binding); active || err != nil {
		t.Fatal("wrong generation", err)
	}
	if err := registry.RevokeGuest(ctx, "vm", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.BindGuest(ctx, "vm", 1, "plan", b, expiry); err == nil {
		t.Fatal("replaced revoked generation")
	}
	reused := b
	reused.Key = a.Key
	if _, err := registry.BindGuest(ctx, "vm", 2, "next", reused, expiry); err == nil {
		t.Fatal("reused key")
	}
	reused = b
	reused.UUID = a.UUID
	if _, err := registry.BindGuest(ctx, "vm", 2, "next", reused, expiry); err == nil {
		t.Fatal("reused UUID")
	}
	if _, err := registry.BindGuest(ctx, "vm", 2, "next", b, expiry); err != nil {
		t.Fatal(err)
	}
}
