// Package webui serves the embedded Vue application and its navigation metadata.
package webui

import (
	"embed"
	"encoding/json"
	"io/fs"
	"net/http"
)

//go:embed dist assets
var files embed.FS

var Assets = http.FileServerFS(files)

func Static() http.Handler {
	dist, err := fs.Sub(files, "dist")
	if err != nil {
		panic(err)
	}
	return http.FileServerFS(dist)
}

// PrimeVue inserts an empty style element and its accessibility rules even
// in unstyled mode. Permit just those two contents, keeping style attributes blocked.
const Policy = "default-src 'none'; connect-src 'self'; style-src 'self'; " +
	"style-src-elem 'self' 'sha256-47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU=' 'sha256-Fd0QD0FqL+7/xbtxgLdOiaqgrzQ+aCPAt30l0g1PmgI='; " +
	"img-src 'self'; script-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'"

func Headers(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", Policy)
	w.Header().Set("Referrer-Policy", "same-origin")
}

func Index(w http.ResponseWriter, r *http.Request) {
	// The HTML is identical for every route, user and language.
	http.ServeFileFS(w, r, files, "dist/index.html")
}

func JSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func Navigate(w http.ResponseWriter, path string) {
	JSON(w, http.StatusOK, map[string]string{"Redirect": path})
}

type Page struct {
	Title, CSRF    string
	Managed        bool
	Notice         string
	NoticeError    bool
	Links, Parents []Link
}

// Scheduling is included in authenticated views for the top bar.
type Scheduling struct {
	Pilot, Paused bool
}

func New(r *http.Request, title, csrf string, managed bool) Page {
	p := Page{Title: title, CSRF: csrf, Managed: managed}
	if csrf != "" {
		p.Links, p.Parents = p.Settings(), p.BreadcrumbParents()
	}
	if r.Method == http.MethodGet {
		switch r.URL.Query().Get("notice") {
		case "saved":
			p.Notice = "Settings saved"
		case "verified":
			p.Notice = "GitHub App repository metadata and Actions access verified"
		case "account-created":
			p.Notice = "Administrator account created"
		case "app-removed":
			p.Notice = "GitHub App removed from the controller"
		}
	}
	return p
}

type Link struct {
	Title, URL, Icon, Description string
}

func (p Page) Settings() []Link {
	links := []Link{
		{"Appearance", "/admin/appearance", "sun", "Language and color scheme"},
		{"GitHub access", "/admin/github", "branch", "Connected organizations and repository access"},
		{"Resource limits", "/admin/limits", "sliders", "Reserves, concurrency and cache"},
	}
	if p.Managed {
		links = append(links,
			Link{"Network", "/admin/configuration", "globe", "Controller and agent addresses"},
			Link{"GitHub Apps", "/admin/configuration?section=github", "box", "Register apps and connect organizations"},
			Link{"Host setup", "/admin/configuration?section=hosts", "server", "Platforms and enrollment bundles"},
			Link{"Infrastructure", "/admin/configuration?section=infrastructure", "layers", "Proxmox providers, templates and runner pools"},
			Link{"Runner profiles", "/admin/configuration?section=profiles", "layers", "CPU, memory and disk budgets"},
			Link{"Central cache", "/admin/cache", "box", "Public packages and browser downloads"},
			Link{"Test workflow", "/admin/configuration?section=verify", "play", "Check your first GitHub Actions job"})
	}
	return links
}

func (p Page) BreadcrumbParents() []Link {
	if p.Title == "Assignment history" {
		return []Link{{Title: "Assignments", URL: "/assignments"}}
	}
	settings := Link{Title: "Settings", URL: "/admin"}
	for _, link := range p.Settings() {
		if p.Title == link.Title {
			return []Link{settings}
		}
		if p.Title == "Create a GitHub App" && link.Title == "GitHub Apps" {
			return []Link{settings, link}
		}
	}
	return nil
}
