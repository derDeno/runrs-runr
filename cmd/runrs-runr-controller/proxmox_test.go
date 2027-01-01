package main

import (
	"bytes"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/derDeno/runrs-runr/internal/provider"
)

func TestProxmoxCheckFilesAndDiagnostic(t *testing.T) {
	const secret = "private-test-token"
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/api2/json/version" || r.Header.Get("Authorization") != "PVEAPIToken=ci@pve!pilot="+secret {
			t.Error("unexpected request")
		}
		http.Error(w, secret, http.StatusUnauthorized)
	}))
	defer server.Close()
	dir := t.TempDir()
	write := func(name string, body []byte) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, body, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	write("token", []byte(secret+"\n"))
	write("ca.pem", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))
	body := fmt.Sprintf(`{"Endpoint":%q,"TokenID":"ci@pve!pilot","TokenFile":"token","CAFile":"ca.pem","Target":{"Node":"n1","Storage":"local","Pool":"rr","Bridge":"vmbr1","VMID":301,"TemplateID":900,"DiskGiB":32}}`, server.URL)
	path := write("check.json", []byte(body))
	var out bytes.Buffer
	err := runProxmox(t.Context(), "check", path, "", "", &out)
	if !errors.Is(err, provider.ErrPermission) || strings.Contains(out.String()+err.Error(), secret) {
		t.Fatalf("expected sanitized authorization error: %v", err)
	}
	var report struct {
		OK    bool
		Error string
	}
	if json.Unmarshal(out.Bytes(), &report) != nil || report.OK || report.Error == "" {
		t.Fatal("missing failure diagnostic")
	}
	for _, bad := range []string{body + "{}", strings.Replace(body, `"TokenFile"`, `"Secret"`, 1), strings.Replace(body, "ca.pem", "missing.pem", 1)} {
		out.Reset()
		if err := runProxmox(t.Context(), "check", write("bad.json", []byte(bad)), "", "", &out); err == nil || out.Len() != 0 {
			t.Fatal("invalid configuration reached server")
		}
	}
}
