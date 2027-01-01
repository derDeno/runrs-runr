// Package admin serves the private operator interface.
package admin

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/derDeno/runrs-runr/internal/control"
	"github.com/derDeno/runrs-runr/internal/github"
	"github.com/derDeno/runrs-runr/internal/host"
	"github.com/derDeno/runrs-runr/internal/scheduler"
	"github.com/derDeno/runrs-runr/internal/webui"
)

const sessionName = "runner_session"
const sessionLifetime = 8 * time.Hour

type Options struct {
	Done         <-chan struct{}
	Origin       string
	Observer     *github.Observer
	Store        *control.Store
	Hosts        *host.Registry
	Relay        *host.Controller
	AgentRelease func(context.Context, string) (host.AgentUpdate, error)
	AgentUpgrade func(http.ResponseWriter, *http.Request) error
	Scheduler    *scheduler.Scheduler
	Pilot        scheduler.Config
	Logger       *slog.Logger
	Access       *Access
	Authenticate func(string, string) bool
	Configure    http.Handler
	Managed      bool
}

type session struct {
	key, csrf string
	expires   time.Time
}

type Server struct {
	Options
	*Access
	hostChanges sync.Mutex
}

type Access struct {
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
	if options.Access == nil {
		options.Access = NewAccess()
	}
	if options.Authenticate == nil {
		options.Authenticate = options.Observer.Authenticate
	}
	return &Server{Options: options, Access: options.Access}, nil
}

var dashboards = map[string]string{
	"/overview": "Overview", "/jobs": "Jobs", "/assignments": "Assignments", "/runners": "Runners",
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /readyz", s.Observer.Ready)
	mux.Handle("GET /assets/", webui.Assets)
	mux.Handle("GET /static/", webui.Static())
	mux.HandleFunc("GET /login", webui.Index)
	mux.HandleFunc("GET /api/login", func(w http.ResponseWriter, r *http.Request) {
		s.signIn(w, r, http.StatusOK, "")
	})
	mux.HandleFunc("POST /api/login", s.login)
	mux.Handle("POST /api/logout", s.protected(http.HandlerFunc(s.logout)))
	add := func(path string, handler http.HandlerFunc) {
		route := path
		if path == "/overview" {
			route = "/{$}"
		}
		mux.Handle("GET "+route, s.protected(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if path == "/overview" && r.URL.RawQuery != "" {
				http.Redirect(w, r, "/jobs?"+r.URL.RawQuery, http.StatusSeeOther)
				return
			}
			webui.Index(w, r)
		})))
		mux.Handle("GET /api"+path, s.protected(handler))
	}
	for path := range dashboards {
		add(path, s.page)
	}
	for path := range adminPages {
		add(path, s.page)
	}
	mux.Handle("GET /admin/agents", s.protected(http.RedirectHandler("/admin/hosts", http.StatusSeeOther)))
	mux.Handle("GET /admin/scheduling", s.protected(http.RedirectHandler("/", http.StatusSeeOther)))
	add("/admin/runner", s.runner)
	mux.Handle("GET /api/events", s.protected(http.HandlerFunc(s.events)))
	mux.Handle("POST /api/admin", s.protected(http.HandlerFunc(s.change)))
	if s.Configure != nil {
		add("/admin/cache", s.Configure.ServeHTTP)
		mux.Handle("POST /api/admin/cache", s.protected(s.Configure))
		add("/admin/configuration", s.Configure.ServeHTTP)
		mux.Handle("POST /api/admin/configuration", s.protected(s.Configure))
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		webui.Headers(w)
		if s.Managed {
			// A managed SPA can submit a GitHub App manifest from any entry route.
			w.Header().Set("Content-Security-Policy", webui.Policy+" https://github.com")
		}
		if r.URL.Path != "/readyz" && !s.validOrigin(r) {
			http.Error(w, "administrator origin rejected", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (s *Server) validOrigin(r *http.Request) bool {
	origin := s.requestOrigin(r)
	return origin != "" && (r.Method != http.MethodPost || r.Header.Get("Origin") == origin)
}

func (s *Server) requestOrigin(r *http.Request) string {
	local := localHost(r.Host)
	if s.Origin != "" && !(s.Managed && (local || LocalHTTPAccess(r))) {
		origin, _ := url.Parse(s.Origin)
		if strings.EqualFold(origin.Host, r.Host) {
			return s.Origin
		}
		return ""
	}
	if !s.Managed && !local {
		return ""
	}
	origin := httpOrigin(r.Host)
	if origin == nil {
		return ""
	}
	// A TLS-terminating tunnel forwards the browser's scheme. The Host
	// header still determines which origin may submit forms.
	if s.Managed && (r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https") {
		origin.Scheme = "https"
	}
	return origin.String()
}

// ValidHTTPOrigin checks the request host and requires same-origin form submissions.
func ValidHTTPOrigin(r *http.Request) bool {
	origin := httpOrigin(r.Host)
	return origin != nil && (r.Method != http.MethodPost || r.Header.Get("Origin") == origin.String())
}

func httpOrigin(host string) *url.URL {
	origin, err := url.Parse("http://" + host)
	if err != nil || origin.Hostname() == "" || origin.User != nil || origin.Path != "" ||
		origin.RawQuery != "" || origin.ForceQuery || origin.Fragment != "" {
		return nil
	}
	return origin
}

func localHost(host string) bool {
	origin := httpOrigin(host)
	if origin == nil {
		return false
	}
	ip := net.ParseIP(origin.Hostname())
	return origin.Hostname() == "localhost" || (ip != nil && ip.IsLoopback())
}

// LocalHTTPAccess reports whether a browser is using the local maintenance address.
func LocalHTTPAccess(r *http.Request) bool {
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") != "" {
		return false
	}
	if localHost(r.Host) {
		return true
	}
	origin := httpOrigin(r.Host)
	if origin == nil || !localIP(origin.Hostname()) {
		return false
	}
	peer, _, err := net.SplitHostPort(r.RemoteAddr)
	return err == nil && localIP(peer)
}

func localIP(host string) bool {
	ip, err := netip.ParseAddr(host)
	ip = ip.Unmap()
	return err == nil && (ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast())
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
		s.signIn(w, r, http.StatusTooManyRequests, "Please wait a second and try again.")
		return
	}
	if !s.Authenticate(r.PostForm.Get("username"), r.PostForm.Get("password")) {
		s.nextLogin = now.Add(time.Second)
		s.mu.Unlock()
		s.signIn(w, r, http.StatusUnauthorized, "The username or password was incorrect.")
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
		s.signIn(w, r, http.StatusTooManyRequests, "Administrator session limit reached.")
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
	http.SetCookie(w, s.cookie(r, item.key, int(sessionLifetime.Seconds())))
	destination := "/"
	if s.Managed && len(s.Observer.Connections()) == 0 {
		destination = "/admin/configuration"
	}
	webui.Navigate(w, destination)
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
			if r.Method == http.MethodGet && !strings.HasPrefix(r.URL.Path, "/api/") {
				http.Redirect(w, r, "/login", http.StatusSeeOther)
			} else {
				s.signIn(w, r, http.StatusUnauthorized, "Your session has expired. Sign in again.")
			}
			return
		}
		if r.Method == http.MethodPost {
			limit := int64(16 << 10)
			if r.URL.Path == "/api/admin/configuration" {
				limit = 128 << 10
			}
			r.Body = http.MaxBytesReader(w, r.Body, limit)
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
	http.SetCookie(w, s.cookie(r, "", -1))
	webui.Navigate(w, "/login")
}

func (s *Server) cookie(r *http.Request, value string, maxAge int) *http.Cookie {
	mode := http.SameSiteStrictMode
	if s.Managed {
		mode = http.SameSiteLaxMode
	}
	return &http.Cookie{Name: sessionName, Value: value, Path: "/", MaxAge: maxAge,
		HttpOnly: true, Secure: strings.HasPrefix(s.requestOrigin(r), "https://"), SameSite: mode}
}

func NewAccess() *Access { return &Access{sessions: make(map[string]session)} }

func CSRF(r *http.Request) string {
	current, _ := r.Context().Value(sessionKey{}).(session)
	return current.csrf
}

func (s *Server) signIn(w http.ResponseWriter, r *http.Request, status int, message string) {
	p := webui.New(r, "Sign in", "", s.Managed)
	if message != "" {
		p.Notice, p.NoticeError = message, true
	}
	webui.JSON(w, status, p)
}
