package github

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"
)

func (o *Observer) WebhookHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /webhooks/github/{app}", o.webhook)
	return mux
}

func (o *Observer) webhook(w http.ResponseWriter, r *http.Request) {
	app := r.PathValue("app")
	var secret []byte
	for _, candidate := range o.settings.Apps {
		if candidate.Name == app {
			secret = candidate.secret
			break
		}
	}
	if len(secret) == 0 {
		http.NotFound(w, r)
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2<<20))
	if err != nil {
		http.Error(w, "unreadable or oversized webhook body", http.StatusBadRequest)
		return
	}
	if !validSignature(secret, raw, r.Header.Get("X-Hub-Signature-256")) {
		http.Error(w, "invalid webhook signature", http.StatusUnauthorized)
		return
	}
	if r.Header.Get("X-GitHub-Event") != "workflow_job" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	delivery := r.Header.Get("X-GitHub-Delivery")
	var payload struct {
		Action       string
		Installation struct{ ID int64 }
		Repository   Repository
		Organization struct{ Login string }
		Job          githubJob `json:"workflow_job"`
	}
	if len(delivery) == 0 || len(delivery) > 128 || json.Unmarshal(raw, &payload) != nil {
		http.Error(w, "invalid webhook", http.StatusBadRequest)
		return
	}
	repo, ok := o.settings.authorize(app, payload.Installation.ID, payload.Repository.ID)
	if !ok || !o.settings.organizationMatches(app, payload.Installation.ID, payload.Organization.Login) {
		http.Error(w, "installation or repository not allowed", http.StatusForbidden)
		return
	}
	policy, err := o.operator.Read(r.Context())
	if err != nil {
		http.Error(w, "operator settings unavailable", http.StatusServiceUnavailable)
		return
	}
	if !policy.Observes(payload.Installation.ID, repo.ID) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if payload.Action != payload.Job.Status {
		http.Error(w, "workflow job status does not match the event", http.StatusBadRequest)
		return
	}
	job, ok := o.settings.observe(payload.Installation.ID, repo, payload.Job)
	if !ok {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	if err := o.store.receive(ctx, app, delivery, job); err != nil {
		o.log.Error("store GitHub webhook", "app", app, "delivery", delivery, "error", err)
		http.Error(w, "webhook temporarily unavailable", http.StatusServiceUnavailable)
		return
	}
	select {
	case o.wake <- struct{}{}:
	default:
	}
	w.WriteHeader(http.StatusAccepted)
}

func validSignature(secret, content []byte, header string) bool {
	value, ok := strings.CutPrefix(header, "sha256=")
	if !ok || len(value) != sha256.Size*2 {
		return false
	}
	provided, err := hex.DecodeString(value)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write(content)
	return hmac.Equal(mac.Sum(nil), provided)
}
