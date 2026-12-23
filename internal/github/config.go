package github

import (
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type Settings struct {
	AdminPasswordFile string            `json:"admin_password_file"`
	SyncInterval      string            `json:"sync_interval"`
	Profiles          map[string]string `json:"profiles"`
	Apps              []App             `json:"apps"`
	password          string
	interval          time.Duration
}

type App struct {
	Name              string         `json:"name"`
	ClientID          string         `json:"client_id"`
	PrivateKeyFile    string         `json:"private_key_file"`
	WebhookSecretFile string         `json:"webhook_secret_file"`
	Installations     []Installation `json:"installations"`
	key               *rsa.PrivateKey
	secret            []byte
}

type Installation struct {
	ID            int64        `json:"id"`
	Organization  string       `json:"organization"`
	RunnerGroupID int64        `json:"runner_group_id"`
	Repositories  []Repository `json:"repositories"`
}

type Repository struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

var segment = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9_.-]*$`)

func LoadSettings(path string) (Settings, error) {
	var settings Settings
	file, err := os.Open(path)
	if err != nil {
		return settings, err
	}
	defer file.Close()
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&settings); err != nil {
		return settings, err
	}
	err = settings.prepare(filepath.Dir(path))
	return settings, err
}

func (s *Settings) prepare(base string) error {
	password, err := readSecret(base, s.AdminPasswordFile)
	if err != nil {
		return fmt.Errorf("admin password: %w", err)
	}
	s.password = string(password)
	return s.prepareApps(func(app *App) error {
		key, err := readSecret(base, app.PrivateKeyFile)
		if err != nil {
			return err
		}
		app.key, err = parseKey(key)
		if err != nil {
			return err
		}
		app.secret, err = readSecret(base, app.WebhookSecretFile)
		return err
	})
}

type Credentials struct {
	Name, ClientID, PrivateKey, WebhookSecret string
}

func (c Credentials) app() (App, error) {
	if !segment.MatchString(c.Name) || c.ClientID == "" || c.WebhookSecret == "" {
		return App{}, errors.New("app name, client ID and webhook secret are required")
	}
	key, err := parseKey([]byte(c.PrivateKey))
	return App{Name: c.Name, ClientID: c.ClientID, key: key, secret: []byte(c.WebhookSecret)}, err
}

type ManagedApp struct {
	Credentials
	Installations []Installation
}

func ManagedSettings(profiles map[string]string, apps []ManagedApp) (Settings, error) {
	settings := Settings{Profiles: profiles, interval: time.Minute}
	for _, spec := range apps {
		if len(spec.Installations) == 0 {
			continue
		}
		app, err := spec.Credentials.app()
		if err != nil {
			return settings, err
		}
		app.Installations = spec.Installations
		settings.Apps = append(settings.Apps, app)
	}
	if len(settings.Apps) == 0 {
		return settings, nil
	}
	err := settings.prepareApps(func(*App) error { return nil })
	return settings, err
}

func (s *Settings) prepareApps(load func(*App) error) error {
	var err error
	s.interval = time.Minute
	if s.SyncInterval != "" {
		s.interval, err = time.ParseDuration(s.SyncInterval)
		if err != nil || s.interval < time.Second {
			return errors.New("sync_interval must be a duration of at least one second")
		}
	}
	if len(s.Profiles) == 0 || len(s.Apps) == 0 {
		return errors.New("at least one profile and GitHub App are required")
	}
	labels := map[string]string{}
	for profile, label := range s.Profiles {
		label = strings.ToLower(label)
		if !segment.MatchString(profile) || !segment.MatchString(label) || labels[label] != "" {
			return fmt.Errorf("invalid profile or duplicate label for %q", profile)
		}
		labels[label] = profile
	}
	seenApps := map[string]bool{}
	seenInstallations := map[int64]bool{}
	for i := range s.Apps {
		app := &s.Apps[i]
		if !segment.MatchString(app.Name) || app.ClientID == "" || seenApps[app.Name] || len(app.Installations) == 0 {
			return fmt.Errorf("invalid or duplicate app %q", app.Name)
		}
		seenApps[app.Name] = true
		if err := load(app); err != nil {
			return fmt.Errorf("app %s credentials: %w", app.Name, err)
		}
		for _, install := range app.Installations {
			if install.ID <= 0 || seenInstallations[install.ID] || !segment.MatchString(install.Organization) ||
				install.RunnerGroupID <= 0 || len(install.Repositories) == 0 {
				return fmt.Errorf("invalid or duplicate installation %d", install.ID)
			}
			seenInstallations[install.ID] = true
			repos := map[int64]bool{}
			for _, repo := range install.Repositories {
				if repo.ID <= 0 || repos[repo.ID] || !segment.MatchString(repo.Name) {
					return fmt.Errorf("installation %d has an invalid or duplicate repository %d", install.ID, repo.ID)
				}
				repos[repo.ID] = true
			}
		}
	}
	return nil
}

func readSecret(base, path string) ([]byte, error) {
	if path == "" {
		return nil, errors.New("missing file reference")
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(base, path)
	}
	value, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	trimmed := strings.TrimRight(string(value), "\r\n")
	if trimmed == "" {
		return nil, errors.New("empty secret file")
	}
	return []byte(trimmed), nil
}

func parseKey(value []byte) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode(value)
	if block == nil {
		return nil, errors.New("expected a PEM encoded RSA private key")
	}
	switch block.Type {
	case "RSA PRIVATE KEY":
		return x509.ParsePKCS1PrivateKey(block.Bytes)
	case "PRIVATE KEY":
		key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, err
		}
		if private, ok := key.(*rsa.PrivateKey); ok {
			return private, nil
		}
	}
	return nil, errors.New("expected a PKCS#1 or PKCS#8 RSA private key")
}
