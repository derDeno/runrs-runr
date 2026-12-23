package github

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type installationToken struct {
	Value   string    `json:"token"`
	Expires time.Time `json:"expires_at"`
}

type api struct {
	base         string
	client       *http.Client
	app          App
	installation Installation
	token        installationToken
	blockedUntil time.Time
	provision    bool
}

func newAPI(app App, install Installation, provision bool) *api {
	return &api{
		base: "https://api.github.com",
		client: &http.Client{Timeout: 15 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		app: app, installation: install, provision: provision,
	}
}

func appJWT(app App, now time.Time) (string, error) {
	encode := base64.RawURLEncoding.EncodeToString
	claims, err := json.Marshal(struct {
		Issuer  string `json:"iss"`
		Issued  int64  `json:"iat"`
		Expires int64  `json:"exp"`
	}{app.ClientID, now.Add(-time.Minute).Unix(), now.Add(5 * time.Minute).Unix()})
	if err != nil {
		return "", err
	}
	content := encode([]byte(`{"alg":"RS256","typ":"JWT"}`)) + "." + encode(claims)
	digest := sha256.Sum256([]byte(content))
	signature, err := rsa.SignPKCS1v15(rand.Reader, app.key, crypto.SHA256, digest[:])
	if err != nil {
		return "", err
	}
	return content + "." + encode(signature), nil
}

func (a *api) accessToken(ctx context.Context) (string, error) {
	now := time.Now()
	if a.token.Value != "" && a.token.Expires.After(now.Add(time.Minute)) {
		return a.token.Value, nil
	}
	jwt, err := appJWT(a.app, now)
	if err != nil {
		return "", err
	}
	var ids []int64
	for _, repo := range a.installation.Repositories {
		ids = append(ids, repo.ID)
	}
	permissions := map[string]string{"actions": "read"}
	if a.provision {
		permissions["organization_self_hosted_runners"] = "write"
	}
	body, err := json.Marshal(map[string]any{
		"repository_ids": ids,
		"permissions":    permissions,
	})
	if err != nil {
		return "", err
	}
	var token installationToken
	_, err = a.request(ctx, http.MethodPost, fmt.Sprintf("%s/app/installations/%d/access_tokens", a.base, a.installation.ID), jwt, body, &token)
	if err != nil {
		return "", err
	}
	if token.Value == "" || !token.Expires.After(now) {
		return "", fmt.Errorf("GitHub returned an empty or expired installation token")
	}
	a.token = token
	return token.Value, nil
}

func (a *api) get(ctx context.Context, endpoint string, out any) (http.Header, error) {
	return a.authenticated(ctx, http.MethodGet, endpoint, nil, out)
}

func (a *api) authenticated(ctx context.Context, method, endpoint string, body []byte, out any) (http.Header, error) {
	token, err := a.accessToken(ctx)
	if err != nil {
		return nil, err
	}
	headers, err := a.request(ctx, method, endpoint, token, body, out)
	if status, ok := err.(apiStatusError); ok && status.code == http.StatusUnauthorized {
		a.token = installationToken{}
	}
	return headers, err
}

type apiStatusError struct{ code int }

func (e apiStatusError) Error() string { return fmt.Sprintf("GitHub API returned HTTP %d", e.code) }

func (a *api) request(ctx context.Context, method, endpoint, token string, body []byte, out any) (http.Header, error) {
	if time.Now().Before(a.blockedUntil) {
		return nil, fmt.Errorf("GitHub rate limit until %s", a.blockedUntil.UTC().Format(time.RFC3339))
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "runrs-runr")
	req.Header.Set("X-GitHub-Api-Version", "2026-03-10")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := a.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if retry, err := strconv.Atoi(res.Header.Get("Retry-After")); err == nil && retry > 0 {
		a.blockedUntil = maxTime(a.blockedUntil, time.Now().Add(time.Duration(retry)*time.Second))
	}
	if res.Header.Get("X-RateLimit-Remaining") == "0" {
		if reset, err := strconv.ParseInt(res.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil {
			a.blockedUntil = maxTime(a.blockedUntil, time.Unix(reset, 0))
		}
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		var details struct{ Message string }
		if res.StatusCode == http.StatusForbidden {
			_ = json.NewDecoder(res.Body).Decode(&details)
		}
		if (res.StatusCode == http.StatusTooManyRequests || strings.Contains(strings.ToLower(details.Message), "rate limit")) &&
			!time.Now().Before(a.blockedUntil) {
			a.blockedUntil = time.Now().Add(time.Minute)
		}
		return nil, apiStatusError{res.StatusCode}
	}
	if out != nil {
		err = json.NewDecoder(res.Body).Decode(out)
	}
	return res.Header, err
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func list[T any](ctx context.Context, client *api, endpoint, key string, visit func(T) error) error {
	return paginate(endpoint, func(endpoint string) (string, error) {
		var page map[string]json.RawMessage
		headers, err := client.get(ctx, endpoint, &page)
		if err != nil {
			return "", err
		}
		var items []T
		if err := json.Unmarshal(page[key], &items); err != nil {
			return "", fmt.Errorf("read GitHub %s page: %w", key, err)
		}
		for _, item := range items {
			if err := visit(item); err != nil {
				return "", err
			}
		}
		return nextLink(headers.Get("Link")), nil
	})
}

func paginate(endpoint string, read func(string) (string, error)) error {
	first, err := url.Parse(endpoint)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for endpoint != "" {
		target, err := url.Parse(endpoint)
		if err != nil || target.Scheme != first.Scheme || target.Host != first.Host ||
			target.User != nil || seen[endpoint] {
			return fmt.Errorf("unexpected GitHub pagination link")
		}
		seen[endpoint] = true
		endpoint, err = read(endpoint)
		if err != nil {
			return err
		}
	}
	return nil
}

func nextLink(header string) string {
	for _, part := range strings.Split(header, ",") {
		link, params, ok := strings.Cut(strings.TrimSpace(part), ";")
		if ok && strings.TrimSpace(params) == `rel="next"` && strings.HasPrefix(link, "<") && strings.HasSuffix(link, ">") {
			return link[1 : len(link)-1]
		}
	}
	return ""
}
