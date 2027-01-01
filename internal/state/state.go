// Package state guards a controller data volume and supports offline snapshots.
package state

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/gofrs/flock"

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

func Backup(ctx context.Context, data, archive string) error {
	controller, err := LockController(data)
	if err != nil {
		return err
	}
	defer controller.Close()
	operator, err := LockOperator(data)
	if err != nil {
		return err
	}
	defer operator.Close()
	staging, err := os.MkdirTemp(data, ".backup-")
	if err != nil {
		return err
	}
	defer os.Remove(staging)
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
		defer os.Remove(snapshot)
		if err := vacuum(ctx, source, snapshot); err != nil {
			return err
		}
		names = append(names, name)
	}
	if len(names) == 0 {
		return errors.New("no controller databases found")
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
	zip := gzip.NewWriter(out)
	tarball := tar.NewWriter(zip)
	for _, name := range names {
		if err := add(tarball, filepath.Join(staging, name), name); err != nil {
			return err
		}
	}
	if err := errors.Join(tarball.Close(), zip.Close(), out.Sync(), out.Close()); err != nil {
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
	controller, err := LockController(data)
	if err != nil {
		return err
	}
	defer controller.Close()
	operator, err := LockOperator(data)
	if err != nil {
		return err
	}
	defer operator.Close()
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
	defer os.Remove(staging)
	for _, name := range databases {
		for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
			defer os.Remove(filepath.Join(staging, name+suffix))
		}
	}
	extracted, err := extract(ctx, archive, staging)
	if err != nil {
		return err
	}
	if err := prepareRestoredState(ctx, staging, extracted["hosts.db"]); err != nil {
		return err
	}
	extracted["control.db"] = true
	var moved []string
	for _, name := range databases {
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

func extract(ctx context.Context, archive, staging string) (map[string]bool, error) {
	in, err := os.Open(archive)
	if err != nil {
		return nil, err
	}
	defer in.Close()
	zip, err := gzip.NewReader(in)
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
		if err := check(ctx, path); err != nil {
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
