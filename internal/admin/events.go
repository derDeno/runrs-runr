package admin

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/derDeno/runrs-runr/internal/github"
	"github.com/derDeno/runrs-runr/internal/host"
	"github.com/derDeno/runrs-runr/internal/webui"
)

func (s *Server) snapshot(r *http.Request, path string) (any, error) {
	if title, ok := dashboards[path]; ok {
		page, err := s.Observer.Queue(r, webui.New(r, title, CSRF(r), s.Managed))
		if err != nil || path != "/runners" || s.Hosts == nil {
			return page, err
		}
		// Reports can outlive a scheduler configuration. Keep those runners
		// visible without inventing a GitHub assignment or a history link.
		hosts, err := s.management(r, "/admin/hosts")
		if err != nil {
			return nil, err
		}
		seen := make(map[[2]string]bool)
		for _, a := range page.Assignments {
			seen[[2]string{a.Host, a.ID}] = true
		}
		for _, h := range hosts.Hosts {
			if h.Enrollment != "enrolled" || h.Poll == nil || page.Organization != "" || page.Repository != "" ||
				(page.Host != "" && !strings.EqualFold(page.Host, h.Name)) {
				continue
			}
			for _, status := range h.Poll.Statuses {
				if status.Phase == host.Cleaned || status.Phase == host.Rejected || seen[[2]string{h.Name, status.ID}] ||
					(page.Profile != "" && !strings.EqualFold(page.Profile, status.Profile)) {
					continue
				}
				a := github.AssignmentView{ID: status.ID, Host: h.Name, Profile: status.Profile, ReportOnly: true,
					RunnerPhase: status.Phase, RunnerLastSeen: h.LastSeen, Reason: status.Reason}
				if status.Phase == host.Running {
					a.RunnerOnline = h.RunnerReportFresh
					a.RunnerOfflineSince = h.RunnerOfflineSince
				}
				page.Assignments = append(page.Assignments, a)
			}
		}
		return page, nil
	}
	return s.management(r, path)
}

func (s *Server) page(w http.ResponseWriter, r *http.Request) {
	data, err := s.snapshot(r, strings.TrimPrefix(r.URL.Path, "/api"))
	if err != nil {
		webui.JSON(w, http.StatusServiceUnavailable, map[string]string{"Notice": err.Error()})
		return
	}
	webui.JSON(w, http.StatusOK, data)
}

// Send changed snapshots only. Keep the stream tied to the current runtime
// and recheck the session before each update, including after logout in another tab.
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Query().Get("view")
	if _, ok := dashboards[path]; !ok && path != "/admin/hosts" {
		http.NotFound(w, r)
		return
	}
	current := r.Context().Value(sessionKey{}).(session)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	rc := http.NewResponseController(w)
	tick := time.NewTicker(4 * time.Second)
	defer tick.Stop()
	var previous []byte
	for {
		s.mu.Lock()
		valid := s.sessions[current.key].expires.After(time.Now())
		s.mu.Unlock()
		if !valid {
			fmt.Fprint(w, "event: expired\ndata: {}\n\n")
			return
		}
		data, err := s.snapshot(r, path)
		if err != nil {
			return
		}
		raw, err := json.Marshal(data)
		if err != nil {
			return
		}
		_ = rc.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if !bytes.Equal(previous, raw) {
			_, err = fmt.Fprintf(w, "data: %s\n\n", raw)
			previous = raw
		} else {
			_, err = fmt.Fprint(w, ": keepalive\n\n")
		}
		if err != nil || rc.Flush() != nil {
			return
		}
		select {
		case <-s.Done:
			return
		case <-r.Context().Done():
			return
		case <-tick.C:
		}
	}
}
