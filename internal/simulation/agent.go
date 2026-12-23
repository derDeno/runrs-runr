package simulation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// Runner operations must be safe to repeat after a failed acknowledgement.
type Runner interface {
	Start(context.Context, Assignment) error
	Wait(context.Context, Assignment) error
	Cleanup(context.Context, Assignment) error
}

type Agent struct {
	ControllerURL string
	Client        *http.Client
	Runner        Runner
}

// Step handles one phase so the controller can recover at the last acknowledged phase.
func (a Agent) Step(ctx context.Context) (bool, error) {
	response, err := a.post(ctx, "/simulation/claim")
	if err != nil {
		return false, err
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusNoContent:
		return false, nil
	case http.StatusOK:
	default:
		return false, fmt.Errorf("claim returned %s", response.Status)
	}
	var assignment Assignment
	if err := json.NewDecoder(response.Body).Decode(&assignment); err != nil {
		return false, err
	}
	var operation func(context.Context, Assignment) error
	var next Phase
	switch assignment.Phase {
	case Reserved:
		operation, next = a.Runner.Start, Running
	case Running:
		operation, next = a.Runner.Wait, Completed
	case Completed:
		operation, next = a.Runner.Cleanup, Cleaned
	default:
		return false, fmt.Errorf("assignment %d returned unexpected phase %q", assignment.ID, assignment.Phase)
	}
	if err := operation(ctx, assignment); err != nil {
		return false, fmt.Errorf("assignment %d in phase %s: %w", assignment.ID, assignment.Phase, err)
	}
	return true, a.report(ctx, assignment.ID, next)
}

func (a Agent) report(ctx context.Context, id int64, next Phase) error {
	response, err := a.post(ctx, fmt.Sprintf("/simulation/assignments/%d/%s", id, next))
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		return fmt.Errorf("report for assignment %d returned %s", id, response.Status)
	}
	return nil
}

func (a Agent) post(ctx context.Context, path string) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(a.ControllerURL, "/")+path, nil)
	if err != nil {
		return nil, err
	}
	return a.Client.Do(request)
}

// SimulatedRunner records one start per assignment. No external process runs.
type SimulatedRunner struct {
	Dir string
}

func (r SimulatedRunner) Start(ctx context.Context, assignment Assignment) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	file, err := os.OpenFile(r.marker(assignment), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return file.Close()
}

func (r SimulatedRunner) Wait(ctx context.Context, assignment Assignment) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	_, err := os.Stat(r.marker(assignment))
	return err
}

func (r SimulatedRunner) Cleanup(ctx context.Context, assignment Assignment) error {
	// The simulation only retains its start record for restart verification.
	return r.Wait(ctx, assignment)
}

func (r SimulatedRunner) marker(assignment Assignment) string {
	return filepath.Join(r.Dir, fmt.Sprintf("%d.started", assignment.ID))
}
