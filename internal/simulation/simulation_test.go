package simulation

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestTwoOrganizationsShareOneSlotAcrossRestart(t *testing.T) {
	ctx := t.Context()
	database := filepath.Join(t.TempDir(), "state.db")
	runner := SimulatedRunner{Dir: t.TempDir()}
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	open := func() *Store {
		t.Helper()
		store, err := Open(ctx, database)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		for range 2 {
			if err := store.Import(ctx, Fixture{}); err != nil {
				t.Fatal(err)
			}
		}
		return store
	}

	store := open()
	first, reserved, err := store.Claim(ctx)
	if err != nil || !reserved || first == nil || first.Job.Organization != "example-alpha" {
		t.Fatalf("expected oldest job to reserve slot, got %+v, %t, %v", first, reserved, err)
	}
	if _, err := store.Report(ctx, first.ID, Cleaned); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("cleanup before start should be rejected, got %v", err)
	}
	handler := (Controller{Store: store, Log: logger}).Handler()
	dropReport := fmt.Sprintf("/simulation/assignments/%d/running", first.ID)
	before := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == dropReport {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	defer before.Close()
	agent := Agent{ControllerURL: before.URL, Client: before.Client(), Runner: runner}
	if _, err := agent.Step(ctx); err == nil {
		t.Fatal("expected start acknowledgement to fail")
	}
	assertStarts(t, runner.Dir, 1)
	before.Close()
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	store = open()
	after := httptest.NewServer((Controller{Store: store, Log: logger}).Handler())
	defer after.Close()
	agent = Agent{ControllerURL: after.URL, Client: after.Client(), Runner: SimulatedRunner{Dir: runner.Dir}}
	response, err := after.Client().Get(after.URL + "/readyz")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		t.Fatalf("unexpected readiness status %s", response.Status)
	}

	assertClaim(t, ctx, store, first.ID, Reserved)
	step(t, ctx, agent) // Retry the start for the same assignment.
	assertClaim(t, ctx, store, first.ID, Running)
	assertStarts(t, runner.Dir, 1)
	if err := agent.report(ctx, first.ID, Running); err != nil {
		t.Fatal(err)
	}
	step(t, ctx, agent) // Complete the job while retaining the slot.
	if err := agent.report(ctx, first.ID, Running); err != nil {
		t.Fatal(err)
	}
	assertClaim(t, ctx, store, first.ID, Completed)
	assertStarts(t, runner.Dir, 1)
	step(t, ctx, agent) // Confirm cleanup and release the slot.

	second, reserved, err := store.Claim(ctx)
	if err != nil || !reserved || second == nil || second.ID == first.ID || second.Job.Organization != "example-bravo" {
		t.Fatalf("expected second organization to reserve slot after cleanup, got %+v, %t, %v", second, reserved, err)
	}
	if err := agent.report(ctx, first.ID, Cleaned); err != nil {
		t.Fatal(err)
	}
	assertClaim(t, ctx, store, second.ID, Reserved)
	for range 3 {
		step(t, ctx, agent)
	}
	if handled, err := agent.Step(ctx); handled || err != nil {
		t.Fatalf("expected drained queue, got handled=%t, err=%v", handled, err)
	}
	assertStarts(t, runner.Dir, 2)
}

func assertClaim(t *testing.T, ctx context.Context, store *Store, id int64, phase Phase) {
	t.Helper()
	current, reserved, err := store.Claim(ctx)
	if err != nil || reserved || current == nil || current.ID != id || current.Phase != phase {
		t.Fatalf("expected existing assignment %d in phase %s, got %+v, %t, %v", id, phase, current, reserved, err)
	}
}

func step(t *testing.T, ctx context.Context, agent Agent) {
	t.Helper()
	if handled, err := agent.Step(ctx); !handled || err != nil {
		t.Fatalf("expected an agent step, got handled=%t, err=%v", handled, err)
	}
}

func assertStarts(t *testing.T, dir string, want int) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != want {
		t.Fatalf("got %d simulated starts, want %d", len(entries), want)
	}
}
