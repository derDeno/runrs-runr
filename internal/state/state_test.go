package state

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/derDeno/runrs-runr/internal/bootstrap/guest"
	"github.com/derDeno/runrs-runr/internal/control"
	"github.com/derDeno/runrs-runr/internal/host"
)

func TestOfflineRestorePausesStartsAndInvalidatesReports(t *testing.T) {
	ctx := t.Context()
	source, destination := t.TempDir(), t.TempDir()
	testKey(t, source, backupKey)
	snapshot := filepath.Join(t.TempDir(), "backup.sio")
	hosts, err := host.OpenRegistry(ctx, filepath.Join(source, "hosts.db"))
	if err != nil {
		t.Fatal(err)
	}
	code, err := hosts.Invite(ctx, "pending-host")
	if err != nil {
		t.Fatal(err)
	}
	id, _, err := guest.New("aaaaaaaa-2222-3333-4444-555555555555")
	if err != nil {
		t.Fatal(err)
	}
	binding, err := hosts.BindGuest(ctx, "pilot", 1, "plan", id, time.Now().Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if err := hosts.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(source, "hosts.db"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(ctx, `INSERT INTO hosts(name,deadline,serial,certificate,report,last_seen)
		VALUES ('enrolled-host',0,'123','certificate','{"version":2,"statuses":[]}',unixepoch())`)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()

	lock, err := LockController(source)
	if err != nil {
		t.Fatal(err)
	}
	if err := Backup(ctx, source, snapshot); err == nil {
		t.Fatal("backup unexpectedly ran against a live controller")
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	if err := Backup(ctx, source, snapshot); err != nil {
		t.Fatal(err)
	}
	if err := Backup(ctx, source, snapshot); err == nil {
		t.Fatal("existing backup was overwritten")
	}
	if err := Restore(ctx, destination, snapshot); err != nil {
		t.Fatal(err)
	}
	if err := Restore(ctx, destination, snapshot); err == nil {
		t.Fatal("nonempty destination was overwritten")
	}
	policy, err := control.Open(ctx, filepath.Join(destination, "control.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer policy.Close()
	settings, err := policy.Read(ctx)
	if err != nil || !settings.StartsPaused || !settings.ProviderRestoreLock {
		t.Fatalf("restore did not pause new starts: %+v, %v", settings, err)
	}
	registry, err := host.OpenRegistry(ctx, filepath.Join(destination, "hosts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer registry.Close()
	if active, err := registry.GuestActive(ctx, binding); err != nil || active {
		t.Fatal("restored guest still active", err)
	}
	if _, err := registry.BindGuest(ctx, "pilot", 1, "plan", id, time.Now().Add(time.Minute)); err == nil {
		t.Fatal("restored guest could enroll again")
	}
	records, err := registry.List(ctx)
	if err != nil || len(records) != 2 || records[0].Name != "enrolled-host" || records[0].Enrollment != "enrolled" ||
		records[0].Poll != nil || !records[0].SeenAt.IsZero() || records[1].Enrollment != "expired" {
		t.Fatalf("restored stale report or lost identity: %+v, %v", records, err)
	}
	if newCode, err := registry.Invite(ctx, "pending-host"); err != nil || newCode == code {
		t.Fatal("restore did not invalidate the old invitation")
	}
	if _, err := os.Stat(filepath.Join(destination, "logs")); !os.IsNotExist(err) {
		t.Fatal("unexpected log data in backup")
	}
}
