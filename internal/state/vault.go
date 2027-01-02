package state

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sync"
)

const (
	providerKey = "RUNRS_PROVIDER_KEY_FILE"
	backupKey   = "RUNRS_BACKUP_KEY_FILE"
	vaultName   = "provider-secrets.enc"
	vaultHeader = "runrs-provider-v1\n"
	maxVault    = 16 << 20
)

var (
	errKey   = errors.New("expected an external private key file with 32 random bytes and mode 0600 or 0400")
	errVault = errors.New("provider secrets unavailable: check RUNRS_PROVIDER_KEY_FILE and run statectl migrate-secrets for legacy files")
	validRef = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9-]{0,47}$")
	vaultMu  sync.Mutex
)

func external(data, path string) bool {
	root, err := filepath.Abs(data)
	if err != nil {
		return false
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return false
	}
	parent, err := filepath.Abs(filepath.Dir(path))
	if err != nil {
		return false
	}
	parent, err = filepath.EvalSymlinks(parent)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(root, filepath.Join(parent, filepath.Base(path)))
	return err == nil && !filepath.IsLocal(rel)
}

func Keygen(data, path string) error {
	if err := os.MkdirAll(data, 0700); err != nil {
		return err
	}
	if !external(data, path) {
		return errKey
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	var k [32]byte
	rand.Read(k[:])
	_, err = f.Write(k[:])
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		os.Remove(path)
	}
	return err
}

func privateFile(path string, limit int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || (info.Mode().Perm() != 0600 && info.Mode().Perm() != 0400) || info.Size() > limit {
		return nil, errKey
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	current, err := f.Stat()
	if err != nil || !os.SameFile(info, current) {
		return nil, errKey
	}
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(b) == 0 || int64(len(b)) > limit {
		return nil, errKey
	}
	return b, nil
}

func readKey(data, path string) ([]byte, error) {
	if path == "" || !external(data, path) {
		return nil, errKey
	}
	b, err := privateFile(path, 32)
	if err != nil || len(b) != 32 {
		return nil, errKey
	}
	return b, nil
}

type secrets map[string]string

func gcm(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func loadVault(data string, key []byte) (secrets, error) {
	b, err := privateFile(filepath.Join(data, vaultName), maxVault)
	if err != nil {
		return nil, err
	}
	payload, ok := bytes.CutPrefix(b, []byte(vaultHeader))
	if !ok {
		return nil, errVault
	}
	a, err := gcm(key)
	if err != nil {
		return nil, err
	}
	plain, err := a.Open(nil, nil, payload, []byte(vaultHeader))
	var values secrets
	if err != nil || json.Unmarshal(plain, &values) != nil || values == nil {
		return nil, errVault
	}
	return values, nil
}

// The old vault remains usable up to the single rename, including during rotation.
func saveVault(data string, key []byte, values secrets) error {
	plain, err := json.Marshal(values)
	if err != nil {
		return err
	}
	a, err := gcm(key)
	if err != nil {
		return err
	}
	b := a.Seal([]byte(vaultHeader), nil, plain, []byte(vaultHeader))
	if len(b) > maxVault {
		return errVault
	}
	f, err := os.CreateTemp(data, ".vault-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), filepath.Join(data, vaultName)); err != nil {
		return err
	}
	dir, err := os.Open(data)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func ProviderSecret(data, ref string) (string, error) {
	key, err := readKey(data, os.Getenv(providerKey))
	if err != nil {
		return "", errVault
	}
	values, err := loadVault(data, key)
	if err != nil || values[ref] == "" {
		return "", errVault
	}
	return values[ref], nil
}

// The controller holds the volume lock. Serialize read-modify-write cycles
// while configuration commits keep both the old and new references usable.
func UpdateSecrets(data string, add map[string]string, remove ...string) error {
	vaultMu.Lock()
	defer vaultMu.Unlock()
	key, err := readKey(data, os.Getenv(providerKey))
	if err != nil {
		return errVault
	}
	values, err := loadVault(data, key)
	if errors.Is(err, os.ErrNotExist) && len(add) > 0 {
		if _, err := os.Lstat(filepath.Join(data, "provider-secrets")); !errors.Is(err, os.ErrNotExist) {
			return errVault
		}
		refs, checkErr := references(context.Background(), data)
		if checkErr != nil || len(refs) > 0 {
			return errVault
		}
		values = secrets{}
	} else if err != nil {
		return errVault
	}
	for ref, value := range add {
		if !validRef.MatchString(ref) || value == "" || values[ref] != "" {
			return errVault
		}
		values[ref] = value
	}
	for _, ref := range remove {
		delete(values, ref)
	}
	return saveVault(data, key, values)
}

// Only references from the committed setup snapshot belong in a backup.
func references(ctx context.Context, data string) (map[string]bool, error) {
	refs := map[string]bool{}
	path := filepath.Join(data, "setup.db")
	if info, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return refs, nil
	} else if err != nil || !info.Mode().IsRegular() {
		return nil, errVault
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	var raw []byte
	err = db.QueryRowContext(ctx, "SELECT body FROM managed_config WHERE id=1").Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return refs, nil
	}
	var cfg struct {
		Providers map[string]struct{ SecretRef, ACLSecretRef string }
	}
	if err != nil || json.Unmarshal(raw, &cfg) != nil {
		return nil, errVault
	}
	for _, p := range cfg.Providers {
		for _, ref := range []string{p.SecretRef, p.ACLSecretRef} {
			if ref == "" {
				continue
			}
			if !validRef.MatchString(ref) {
				return nil, errVault
			}
			refs[ref] = true
		}
	}
	return refs, nil
}

func selected(refs map[string]bool, values secrets) (secrets, error) {
	result := secrets{}
	for ref := range refs {
		if values[ref] == "" {
			return nil, errVault
		}
		result[ref] = values[ref]
	}
	return result, nil
}

func offline(data string, fn func() error) error {
	c, err := LockController(data)
	if err != nil {
		return err
	}
	defer c.Close()
	o, err := LockOperator(data)
	if err != nil {
		return err
	}
	defer o.Close()
	return fn()
}

func Rotate(data, next string) error {
	return offline(data, func() error {
		old, err := readKey(data, os.Getenv(providerKey))
		if err != nil {
			return err
		}
		key, err := readKey(data, next)
		if err != nil || bytes.Equal(old, key) {
			return errKey
		}
		values, err := loadVault(data, old)
		if err != nil {
			return errVault
		}
		return saveVault(data, key, values)
	})
}

// A retry after interruption can finish removing identical legacy files.
// Never accept plaintext in the normal controller or backup read path.
func Migrate(ctx context.Context, data string) error {
	return offline(data, func() error {
		key, err := readKey(data, os.Getenv(providerKey))
		if err != nil {
			return err
		}
		refs, err := references(ctx, data)
		if err != nil {
			return err
		}
		dir := filepath.Join(data, "provider-secrets")
		info, err := os.Lstat(dir)
		if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
			return errVault
		}
		files, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		values, err := loadVault(data, key)
		if errors.Is(err, os.ErrNotExist) {
			values = secrets{}
		} else if err != nil {
			return errVault
		}
		for _, f := range files {
			if !refs[f.Name()] {
				return errVault
			}
			token, err := privateFile(filepath.Join(dir, f.Name()), 64<<10)
			if err != nil {
				return errVault
			}
			if old := values[f.Name()]; old != "" && old != string(token) {
				return errVault
			}
			values[f.Name()] = string(token)
		}
		if _, err = selected(refs, values); err != nil {
			return err
		}
		if err = saveVault(data, key, values); err != nil {
			return err
		}
		confirmed, err := loadVault(data, key)
		if err != nil {
			return errVault
		}
		for _, f := range files {
			if confirmed[f.Name()] != values[f.Name()] {
				return errVault
			}
		}
		for _, f := range files {
			if err = os.Remove(filepath.Join(dir, f.Name())); err != nil {
				return err
			}
		}
		return os.Remove(dir)
	})
}
