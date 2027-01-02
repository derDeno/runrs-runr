// Package state guards a controller data volume and supports offline snapshots.
package state

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/gofrs/flock"
	"github.com/minio/sio"

	"github.com/derDeno/runrs-runr/internal/control"
	"github.com/derDeno/runrs-runr/internal/host"
)

var databases = []string{"state.db", "github.db", "hosts.db", "pilot.db", "control.db", "setup.db"}

const controllerLock = ".controller.lock"
const operatorLock = ".operator.lock"

func LockController(path string) (*flock.Flock, error) { return lock(path, controllerLock) }
func LockOperator(path string) (*flock.Flock, error)   { return lock(path, operatorLock) }

func lock(path, name string) (*flock.Flock, error) {
	if err := os.MkdirAll(path, 0700); err != nil {
		return nil, err
	}
	l := flock.New(filepath.Join(path, name))
	acquired, err := l.TryLock()
	if err != nil {
		return nil, err
	}
	if !acquired {
		return nil, errors.New("state is in use, stop the controller and finish other operator commands first")
	}
	return l, nil
}

const secretEntry = "provider-tokens.json"

func archiveConfig(data string) (sio.Config, error) {
	key, err := readKey(data, os.Getenv(backupKey))
	if err != nil {
		return sio.Config{}, fmt.Errorf("RUNRS_BACKUP_KEY_FILE: %w", err)
	}
	return sio.Config{MinVersion: sio.Version20, MaxVersion: sio.Version20, Key: key, CipherSuites: []byte{sio.AES_GCM}}, nil
}

func separateKey(data string, archive sio.Config) ([]byte, error) {
	key, err := readKey(data, os.Getenv(providerKey))
	if err != nil || bytes.Equal(key, archive.Key) {
		return nil, errors.New("set RUNRS_PROVIDER_KEY_FILE to a private key distinct from the backup key")
	}
	return key, nil
}

func Backup(ctx context.Context, data, archive string) error {
	return offline(data, func() error { return backup(ctx, data, archive) })
}
func backup(ctx context.Context, data, archive string) error {
	config, err := archiveConfig(data)
	if err != nil {
		return err
	}
	staging, err := os.MkdirTemp(data, ".backup-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	var names []string
	for _, name := range databases {
		source := filepath.Join(data, name)
		info, err := os.Lstat(source)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%s is not a regular database file", name)
		}
		snapshot := filepath.Join(staging, name)
		if err := vacuum(ctx, source, snapshot); err != nil {
			return err
		}
		names = append(names, name)
	}
	if len(names) == 0 {
		return errors.New("no controller databases found")
	}
	refs, err := references(ctx, staging)
	if err != nil {
		return err
	}
	var tokens []byte
	if len(refs) > 0 {
		key, err := separateKey(data, config)
		if err != nil {
			return err
		}
		values, err := loadVault(data, key)
		if err != nil {
			return errVault
		}
		active, err := selected(refs, values)
		if err != nil {
			return err
		}
		tokens, err = json.Marshal(active)
		if err != nil {
			return err
		}
	}
	out, err := os.OpenFile(archive, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		_ = out.Close()
		if !ok {
			_ = os.Remove(archive)
		}
	}()
	// Keep ownership of the file so we can sync after the final authenticated block.
	encrypted, err := sio.EncryptWriter(struct{ io.Writer }{out}, config)
	if err != nil {
		return err
	}
	zip := gzip.NewWriter(encrypted)
	tarball := tar.NewWriter(zip)
	for _, name := range names {
		if err := add(tarball, filepath.Join(staging, name), name); err != nil {
			return err
		}
	}
	if len(tokens) > 0 {
		if err := tarball.WriteHeader(&tar.Header{Name: secretEntry, Mode: 0600, Size: int64(len(tokens)), Typeflag: tar.TypeReg}); err != nil {
			return err
		}
		if _, err := tarball.Write(tokens); err != nil {
			return err
		}
	}
	if err := errors.Join(tarball.Close(), zip.Close(), encrypted.Close(), out.Sync(), out.Close()); err != nil {
		return err
	}
	ok = true
	return nil
}

func vacuum(ctx context.Context, source, snapshot string) error {
	db, err := sql.Open("sqlite", source)
	if err != nil {
		return err
	}
	defer db.Close()
	_, err = db.ExecContext(ctx, "VACUUM INTO ?", snapshot)
	if err != nil {
		return fmt.Errorf("snapshot %s: %w", filepath.Base(source), err)
	}
	return nil
}

func add(w *tar.Writer, path, name string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if err := w.WriteHeader(&tar.Header{Name: name, Mode: 0600, Size: info.Size(), Typeflag: tar.TypeReg}); err != nil {
		return err
	}
	_, err = io.Copy(w, file)
	return err
}

func Restore(ctx context.Context, data, archive string) error {
	return restore(ctx, data, archive, false)
}

// RestoreLegacy is deliberately explicit. Never downgrade after authentication failure.
func RestoreLegacy(ctx context.Context, data, archive string) error {
	return restore(ctx, data, archive, true)
}
func restore(ctx context.Context, data, archive string, legacy bool) error {
	return offline(data, func() error { return restoreLocked(ctx, data, archive, legacy) })
}
func restoreLocked(ctx context.Context, data, archive string, legacy bool) error {
	entries, err := os.ReadDir(data)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Name() != controllerLock && entry.Name() != operatorLock {
			return errors.New("restore needs an empty controller state directory")
		}
	}
	staging, err := os.MkdirTemp(data, ".restore-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	var config sio.Config
	if !legacy {
		config, err = archiveConfig(data)
		if err != nil {
			return err
		}
	}
	extracted, err := extract(ctx, archive, staging, data, config, false)
	if err != nil {
		return err
	}
	if err := prepareRestoredState(ctx, staging, extracted["hosts.db"]); err != nil {
		return err
	}
	extracted["control.db"] = true
	var moved []string
	for _, name := range append([]string{vaultName}, databases...) {
		if !extracted[name] {
			continue
		}
		if err := os.Rename(filepath.Join(staging, name), filepath.Join(data, name)); err != nil {
			for _, prior := range moved {
				_ = os.Rename(filepath.Join(data, prior), filepath.Join(staging, prior))
			}
			return err
		}
		moved = append(moved, name)
	}
	return nil
}

// Verify authenticates the complete archive and checks each SQLite snapshot
// and provider reference. It needs no access to the live provider key.
func Verify(ctx context.Context, data, archive string) error {
	return offline(data, func() error {
		config, err := archiveConfig(data)
		if err != nil {
			return err
		}
		staging, err := os.MkdirTemp(data, ".verify-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(staging)
		_, err = extract(ctx, archive, staging, data, config, true)
		return err
	})
}
func extract(ctx context.Context, archive, staging, data string, config sio.Config, verifyOnly bool) (map[string]bool, error) {
	in, err := os.Open(archive)
	if err != nil {
		return nil, err
	}
	defer in.Close()
	var stream io.Reader = in
	var tokens secrets
	if config.Key != nil {
		stream, err = sio.DecryptReader(in, config)
		if err != nil {
			return nil, err
		}
	}
	zip, err := gzip.NewReader(stream)
	if err != nil {
		return nil, err
	}
	defer zip.Close()
	reader := tar.NewReader(zip)
	found := map[string]bool{}
	allowed := map[string]bool{}
	for _, name := range databases {
		allowed[name] = true
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if config.Key != nil && header.Name == secretEntry && tokens == nil && header.Typeflag == tar.TypeReg && header.Size > 0 && header.Size <= maxVault {
			b, err := io.ReadAll(reader)
			if err != nil || json.Unmarshal(b, &tokens) != nil || len(tokens) == 0 {
				return nil, errVault
			}
			continue
		}
		if !allowed[header.Name] || found[header.Name] || header.Typeflag != tar.TypeReg || header.Size <= 0 {
			return nil, errors.New("unexpected entry in backup")
		}
		path := filepath.Join(staging, header.Name)
		file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return nil, err
		}
		_, err = io.Copy(file, reader)
		if err := errors.Join(err, file.Sync(), file.Close()); err != nil {
			return nil, err
		}
		found[header.Name] = true
	}
	if _, err := io.Copy(io.Discard, zip); err != nil {
		return nil, err
	}
	if len(found) == 0 {
		return nil, errors.New("backup contains no controller databases")
	}
	for name := range found {
		if err := check(ctx, filepath.Join(staging, name)); err != nil {
			return nil, err
		}
	}
	if config.Key != nil {
		refs, err := references(ctx, staging)
		if err != nil {
			return nil, err
		}
		if len(refs) != len(tokens) {
			return nil, errVault
		}
		if len(refs) > 0 {
			active, err := selected(refs, tokens)
			if err != nil {
				return nil, err
			}
			if verifyOnly {
				return found, nil
			}
			key, err := separateKey(data, config)
			if err != nil {
				return nil, err
			}
			if err = saveVault(staging, key, active); err != nil {
				return nil, err
			}
			found[vaultName] = true
		}
	}
	return found, nil
}

func check(ctx context.Context, path string) error {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return err
	}
	defer db.Close()
	var result string
	if err := db.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return fmt.Errorf("integrity check failed for %s", filepath.Base(path))
	}
	return nil
}

func prepareRestoredState(ctx context.Context, staging string, hasHosts bool) error {
	operator, err := control.Open(ctx, filepath.Join(staging, "control.db"))
	if err != nil {
		return err
	}
	defer operator.Close()
	err = operator.Change(ctx, control.Audit{Actor: "statectl", Action: "restore", Detail: "New starts paused; waiting for fresh host reports"}, func(settings *control.Settings) error {
		settings.StartsPaused = true
		settings.ProviderRestoreLock = true
		return nil
	})
	if err != nil || !hasHosts {
		return err
	}
	registry, err := host.OpenRegistry(ctx, filepath.Join(staging, "hosts.db"))
	if err != nil {
		return err
	}
	defer registry.Close()
	return registry.InvalidateReports(ctx)
}
