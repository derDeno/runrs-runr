// Package admin serves the private operator interface.
package admin

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"errors"
	"html/template"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/derDeno/runner-runner/internal/control"
	"github.com/derDeno/runner-runner/internal/github"
	"github.com/derDeno/runner-runner/internal/host"
	"github.com/derDeno/runner-runner/internal/scheduler"
)

//go:embed pages.html
var pages string

var templates = template.Must(template.New("admin").Parse(pages))

const sessionName = "runner_session"
const sessionLifetime = 8 * time.Hour

type Options struct {
	Origin    string
	Observer  *github.Observer
	Store     *control.Store
	Hosts     *host.Registry
	Scheduler *scheduler.Scheduler
	Pilot     scheduler.Config
	Logger    *slog.Logger
}

type session struct {
	key, csrf string
	expires   time.Time
}

type Server struct {
	Options
	mu        sync.Mutex
	sessions  map[string]session
	nextLogin time.Time
}

type sessionKey struct{}

func New(options Options) (*Server, error) {
	if options.Origin != "" {
		origin, err := url.Parse(options.Origin)
		if err != nil || origin.Scheme != "https" || origin.Hostname() == "" || origin.User != nil ||
			origin.Path != "" || origin.RawQuery != "" || origin.Fragment != "" {
			return nil, errors.New("admin-origin must be an HTTPS origin without a path")
		}
	}
	return &Server{Options: options, sessions: make(map[string]session)}, nil
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /readyz", s.Observer.Ready)
	mux.HandleFunc("GET /login", func(w http.ResponseWriter, _ *http.Request) {
		s.render(w, "login", "")
	})
	mux.HandleFunc("POST /login", s.login)
	mux.Handle("POST /logout", s.protected(http.HandlerFunc(s.logout)))
	mux.Handle("GET /{$}", s.protected(http.HandlerFunc(s.Observer.Queue)))
	mux.Handle("GET /admin", s.protected(http.HandlerFunc(s.page)))
	mux.Handle("POST /admin", s.protected(http.HandlerFunc(s.change)))
	mux.Handle("GET /admin/runner", s.protected(http.HandlerFunc(s.runner)))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		w.Header().Set("Referrer-Policy", "same-origin")
		if r.URL.Path != "/readyz" && !s.validOrigin(r) {
			http.Error(w, "administrator origin rejected", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (s *Server) validOrigin(r *http.Request) bool {
	expected := s.Origin
	if expected == "" {
		origin, err := url.Parse("http://" + r.Host)
		if err != nil || origin.User != nil || origin.Path != "" || origin.RawQuery != "" || origin.Fragment != "" {
			return false
		}
		hostname := origin.Hostname()
		if ip := net.ParseIP(hostname); hostname != "localhost" && (ip == nil || !ip.IsLoopback()) {
			return false
		}
		expected = origin.String()
	} else if u, _ := url.Parse(expected); !strings.EqualFold(u.Host, r.Host) {
		return false
	}
	return r.Method != http.MethodPost || r.Header.Get("Origin") == expected
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid sign-in request", http.StatusBadRequest)
		return
	}
	now := time.Now()
	s.mu.Lock()
	if now.Before(s.nextLogin) {
		s.mu.Unlock()
		w.Header().Set("Retry-After", "1")
		http.Error(w, "try again shortly", http.StatusTooManyRequests)
		return
	}
	if !s.Observer.Authenticate(r.PostForm.Get("username"), r.PostForm.Get("password")) {
		s.nextLogin = now.Add(time.Second)
		s.mu.Unlock()
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusUnauthorized)
		s.render(w, "login", "The username or password was incorrect.")
		return
	}
	for k, item := range s.sessions {
		if !item.expires.After(now) {
			delete(s.sessions, k)
		}
	}
	if old, err := r.Cookie(sessionName); err == nil {
		delete(s.sessions, old.Value)
	}
	if len(s.sessions) >= 32 {
		s.mu.Unlock()
		http.Error(w, "administrator session limit reached", http.StatusTooManyRequests)
		return
	}
	item := session{key: rand.Text(), csrf: rand.Text(), expires: now.Add(sessionLifetime)}
	s.sessions[item.key] = item
	s.mu.Unlock()
	if err := s.Store.Record(r.Context(), control.Audit{Actor: "admin", Action: "sign in"}); err != nil {
		s.mu.Lock()
		delete(s.sessions, item.key)
		s.mu.Unlock()
		http.Error(w, "administrator audit unavailable", http.StatusServiceUnavailable)
		return
	}
	http.SetCookie(w, s.cookie(item.key, int(sessionLifetime.Seconds())))
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) protected(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(sessionName)
		var current session
		if err == nil {
			s.mu.Lock()
			current = s.sessions[cookie.Value]
			s.mu.Unlock()
		}
		if !current.expires.After(time.Now()) {
			if r.Method == http.MethodGet {
				http.Redirect(w, r, "/login", http.StatusSeeOther)
			} else {
				http.Error(w, "administrator session required", http.StatusUnauthorized)
			}
			return
		}
		if r.Method == http.MethodPost {
			r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
			if r.ParseForm() != nil || subtle.ConstantTimeCompare([]byte(r.PostForm.Get("csrf")), []byte(current.csrf)) != 1 {
				http.Error(w, "invalid write request", http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), sessionKey{}, current)))
	})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	current := r.Context().Value(sessionKey{}).(session)
	s.mu.Lock()
	delete(s.sessions, current.key)
	s.mu.Unlock()
	http.SetCookie(w, s.cookie("", -1))
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (s *Server) cookie(value string, maxAge int) *http.Cookie {
	return &http.Cookie{Name: sessionName, Value: value, Path: "/", MaxAge: maxAge,
		HttpOnly: true, Secure: s.Origin != "", SameSite: http.SameSiteStrictMode}
}

func (s *Server) render(w http.ResponseWriter, page string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := templates.ExecuteTemplate(w, page, data); err != nil {
		s.Logger.Warn("send administrator view", "error", err)
	}
}
