package simulation

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
)

type Controller struct {
	Store *Store
	Log   *slog.Logger
}

func (c Controller) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /readyz", c.ready)
	mux.HandleFunc("POST /simulation/claim", c.claim)
	mux.HandleFunc("POST /simulation/assignments/{id}/{phase}", c.report)
	return mux
}

func (c Controller) ready(w http.ResponseWriter, r *http.Request) {
	if err := c.Store.Ready(r.Context()); err != nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (c Controller) claim(w http.ResponseWriter, r *http.Request) {
	assignment, reserved, err := c.Store.Claim(r.Context())
	if err != nil {
		c.Log.Error("claim failed", "error", err)
		http.Error(w, "claim failed", http.StatusInternalServerError)
		return
	}
	if assignment == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if reserved {
		c.Log.Info("slot reserved", "assignment_id", assignment.ID, "organization", assignment.Job.Organization, "job_id", assignment.Job.JobID)
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(assignment); err != nil {
		c.Log.Warn("assignment response failed", "assignment_id", assignment.ID, "error", err)
	}
}

func (c Controller) report(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		http.Error(w, "invalid assignment ID", http.StatusBadRequest)
		return
	}
	phase := Phase(r.PathValue("phase"))
	changed, err := c.Store.Report(r.Context(), id, phase)
	switch {
	case errors.Is(err, ErrUnknownAssignment):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.Is(err, ErrInvalidTransition):
		http.Error(w, err.Error(), http.StatusConflict)
	case err != nil:
		c.Log.Error("report failed", "assignment_id", id, "error", err)
		http.Error(w, "report failed", http.StatusInternalServerError)
	default:
		if changed {
			c.Log.Info("assignment updated", "assignment_id", id, "phase", phase)
		}
		w.WriteHeader(http.StatusNoContent)
	}
}
