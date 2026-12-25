// Package webui shares navigation, translations and static assets across controller views.
package webui

import (
	"embed"
	"fmt"
	"html/template"
	"net/http"
	"strings"
)

//go:embed assets/*
var assets embed.FS

var Assets = http.FileServerFS(assets)

const Policy = "default-src 'none'; style-src 'self'; img-src 'self'; script-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'"

//go:embed shell.html
var shell string

type Page struct {
	Lang, Theme, Title, CSRF string
	Managed                  bool
	Notice                   string
	NoticeError              bool
}

func New(r *http.Request, title, csrf string, managed bool) Page {
	p := Page{Title: title, CSRF: csrf, Managed: managed, Lang: Language(r), Theme: "auto"}
	if theme, err := r.Cookie("rr_theme"); err == nil && (theme.Value == "dark" || theme.Value == "light") {
		p.Theme = theme.Value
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

func Language(r *http.Request) string {
	if lang, err := r.Cookie("rr_lang"); err == nil && (lang.Value == "de" || lang.Value == "en") {
		return lang.Value
	}
	if strings.HasPrefix(strings.ToLower(r.Header.Get("Accept-Language")), "de") {
		return "de"
	}
	return "en"
}

type Link struct {
	Title, URL, Icon, Description string
}

func (p Page) Settings() []Link {
	links := []Link{
		{"Appearance", "/admin/appearance", "sun", "Language and color scheme"},
		{"GitHub access", "/admin/github", "branch", "Installations and repository access"},
		{"Scheduling", "/admin/scheduling", "clock", "Pause or resume new jobs"},
		{"Resource limits", "/admin/limits", "sliders", "Reserves, concurrency and cache"},
	}
	if p.Managed {
		links = append(links,
			Link{"Network", "/admin/configuration", "globe", "Controller and agent addresses"},
			Link{"GitHub Apps", "/admin/configuration?section=github", "box", "Register apps and connect organizations"},
			Link{"Host setup", "/admin/configuration?section=hosts", "server", "Platforms and enrollment bundles"},
			Link{"Runner profiles", "/admin/configuration?section=profiles", "layers", "CPU, memory and disk budgets"},
			Link{"Test workflow", "/admin/configuration?section=verify", "play", "Check your first GitHub Actions job"})
	}
	return links
}

type Templates map[string]*template.Template

// Compile one immutable template set per language. Never translate user data.
func Parse(source string) Templates {
	views := Templates{}
	for _, lang := range []string{"en", "de"} {
		views[lang] = template.Must(template.New("ui").Funcs(template.FuncMap{
			"t":   func(value any) string { return Translate(lang, fmt.Sprint(value)) },
			"mib": func(b uint64) uint64 { return b >> 20 },
		}).Parse(shell + source))
	}
	return views
}

func Translate(lang, key string) string {
	if lang == "de" {
		if value, ok := german[key]; ok {
			return value
		}
	}
	return key
}
