package admin

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/derDeno/runrs-runr/internal/webui"
)

func (s *Server) snapshot(r *http.Request, path string) (any, error) {
	if title, ok := dashboards[path]; ok {
		return s.Observer.Queue(r, webui.New(r, title, CSRF(r), s.Managed))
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
	if _, ok := dashboards[path]; !ok && path != "/admin/hosts" && path != "/admin/agents" {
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
