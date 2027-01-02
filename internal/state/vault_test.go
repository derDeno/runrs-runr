package state

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func testKey(t *testing.T, data, name string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "key")
	if err := Keygen(data, path); err != nil {
		t.Fatal(err)
	}
	t.Setenv(name, path)
	return path
}

func setupTokens(t *testing.T, data string) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(data, "setup.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`CREATE TABLE managed_config(id INTEGER PRIMARY KEY,body BLOB);
 CREATE TABLE payload(bytes BLOB);
 INSERT INTO payload VALUES(randomblob(150000));
 INSERT INTO managed_config VALUES(1,'{"Providers":{"lab":{"SecretRef":"run","ACLSecretRef":"acl"}}}')`)
	if err != nil {
		t.Fatal(err)
	}
}

func TestMigrateRotateBackup(t *testing.T) {
	data := t.TempDir()
	setupTokens(t, data)
	key := testKey(t, data, providerKey)
	backup := testKey(t, data, backupKey)
	dir := filepath.Join(data, "provider-secrets")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]string{"run": "pilot-secret", "acl": "access-secret"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := ProviderSecret(data, "run"); err == nil {
		t.Fatal("plaintext fallback")
	}
	archive := filepath.Join(t.TempDir(), "copy.sio")
	if Backup(t.Context(), data, archive) == nil {
		t.Fatal("incomplete backup")
	}
	if err := Migrate(t.Context(), data); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("legacy files retained")
	}
	if err := UpdateSecrets(data, secrets{"unused": "old-secret"}); err != nil {
		t.Fatal(err)
	}
	next := testKey(t, data, "NEXT_KEY")
	lock, err := LockController(data)
	if err != nil {
		t.Fatal(err)
	}
	if Rotate(data, next) == nil {
		t.Fatal("rotation on active controller")
	}
	lock.Close()
	t.Setenv(backupKey, key)
	if Backup(t.Context(), data, archive) == nil {
		t.Fatal("shared provider and backup key")
	}
	t.Setenv(backupKey, backup)
	if err = Backup(t.Context(), data, archive); err != nil {
		t.Fatal(err)
	}
	t.Setenv(providerKey, "")
	if err = Verify(t.Context(), data, archive); err != nil {
		t.Fatal(err)
	}
	t.Setenv(providerKey, key)
	if err = Rotate(data, next); err != nil {
		t.Fatal(err)
	}
	if _, err = ProviderSecret(data, "run"); err == nil {
		t.Fatal("old key accepted")
	}
	t.Setenv(providerKey, next)
	if token, err := ProviderSecret(data, "run"); err != nil || token != "pilot-secret" {
		t.Fatal("rotation failed", err)
	}
	dest := t.TempDir()
	t.Setenv(backupKey, key)
	if Restore(t.Context(), dest, archive) == nil {
		t.Fatal("wrong backup key")
	}
	t.Setenv(backupKey, backup)
	b, err := os.ReadFile(archive)
	if err != nil || bytes.HasPrefix(b, []byte{31, 139}) {
		t.Fatal("unprotected archive")
	}
	for _, bad := range [][]byte{b[:len(b)-1], append(bytes.Clone(b), 1), bytes.Clone(b)} {
		if len(bad) == len(b) {
			bad[len(bad)-1] ^= 1
		}
		path := filepath.Join(t.TempDir(), "bad")
		if err = os.WriteFile(path, bad, 0600); err != nil {
			t.Fatal(err)
		}
		if Verify(t.Context(), data, path) == nil {
			t.Fatal("verified damaged archive")
		}
		if Restore(t.Context(), dest, path) == nil {
			t.Fatal("damaged backup accepted")
		}
	}
	if err = Restore(t.Context(), dest, archive); err != nil {
		t.Fatal(err)
	}
	if token, err := ProviderSecret(dest, "acl"); err != nil || token != "access-secret" {
		t.Fatal("restore failed", err)
	}
	if _, err = ProviderSecret(dest, "unused"); err == nil {
		t.Fatal("retired token included")
	}
	if err = UpdateSecrets(data, nil, "acl"); err != nil {
		t.Fatal(err)
	}
	if Backup(t.Context(), data, archive+".missing") == nil {
		t.Fatal("missing ACL token ignored")
	}
}

func TestKeyProtection(t *testing.T) {
	data := t.TempDir()
	if Keygen(data, filepath.Join(data, "key")) == nil {
		t.Fatal("key in volume")
	}
	path := testKey(t, data, providerKey)
	if Keygen(data, path) == nil {
		t.Fatal("overwritten key")
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if UpdateSecrets(data, secrets{"x": "token"}) == nil {
		t.Fatal("public key file")
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	t.Setenv(providerKey, link)
	if UpdateSecrets(data, secrets{"x": "token"}) == nil {
		t.Fatal("key symlink")
	}
	t.Setenv(providerKey, path)
	if err := UpdateSecrets(data, secrets{"x": "token"}); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(data, vaultName)
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	b[len(b)-1] ^= 1
	if err = os.WriteFile(p, b, 0600); err != nil {
		t.Fatal(err)
	}
	if UpdateSecrets(data, secrets{"other": "value"}) == nil {
		t.Fatal("corrupt vault replaced")
	}
}

func TestLegacyRestoreExplicit(t *testing.T) {
	src := t.TempDir()
	setupTokens(t, src)
	var b bytes.Buffer
	zip := gzip.NewWriter(&b)
	w := tar.NewWriter(zip)
	if err := add(w, filepath.Join(src, "setup.db"), "setup.db"); err != nil {
		t.Fatal(err)
	}
	w.Close()
	zip.Close()
	path := filepath.Join(t.TempDir(), "old.tar.gz")
	if err := os.WriteFile(path, b.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	dest := t.TempDir()
	testKey(t, dest, backupKey)
	if Restore(t.Context(), dest, path) == nil {
		t.Fatal("implicit downgrade")
	}
	if err := RestoreLegacy(t.Context(), dest, path); err != nil {
		t.Fatal(err)
	}
}
