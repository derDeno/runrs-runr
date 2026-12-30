//go:build linux || darwin

package host

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

var updateID = regexp.MustCompile("^[0-9a-f]{32}$")

type agentUpdater struct {
	dir    string
	report UpdateReport
	trial  string
	next   *AgentUpdate
}

// The service always starts the original, administrator-installed executable.
// Only a candidate that has successfully polled can change the next boot.
func openUpdater(data string, enabled bool) (*agentUpdater, error) {
	if !enabled {
		return nil, nil
	}
	dir, err := filepath.Abs(data)
	if err != nil {
		return nil, err
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	var stat unix.Stat_t
	if unix.Stat(dir, &stat) != nil || stat.Uid != uint32(os.Geteuid()) || stat.Mode&0777 != 0700 {
		return nil, errors.New("agent self-updates require a private, agent-owned state directory with mode 0700")
	}
	u := &agentUpdater{dir: dir}
	active, err := os.ReadFile(filepath.Join(dir, "agent-current"))
	if err == nil {
		if !updateID.Match(active) {
			return nil, errors.New("invalid agent-current file")
		}
		u.report.ID = string(active)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	program, err := os.Executable()
	if err != nil {
		return nil, err
	}
	id := strings.TrimPrefix(filepath.Base(program), "agent-")
	if updateID.MatchString(id) && program == u.path(id) {
		if id != u.report.ID {
			u.trial = id
		}
	} else if u.report.ID != "" {
		path := u.path(u.report.ID)
		if unix.Lstat(path, &stat) != nil || stat.Uid != uint32(os.Geteuid()) ||
			stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Mode&0777 != 0700 {
			return nil, errors.New("missing or unsafe agent executable")
		}
		return nil, execAgent(path)
	}
	return u, nil
}

func (u *agentUpdater) path(id string) string {
	return filepath.Join(u.dir, "agent-"+id)
}

func execAgent(path string) error {
	return unix.Exec(path, append([]string{path}, os.Args[1:]...), os.Environ())
}

// Only inspect the pending marker while holding the agent lock. If the
// service restarted the confirmed version, the candidate failed to start.
func (u *agentUpdater) recoverTrial() error {
	pending := filepath.Join(u.dir, "agent-pending")
	raw, err := os.ReadFile(pending)
	if errors.Is(err, os.ErrNotExist) && u.trial == "" {
		return nil
	}
	if err != nil || !updateID.Match(raw) {
		return errors.New("missing or invalid agent-pending file")
	}
	id := string(raw)
	if u.trial != "" {
		if id != u.trial {
			return errors.New("unexpected agent candidate")
		}
		return nil
	}
	if id != u.report.ID {
		_ = os.Remove(u.path(id))
		u.report = UpdateReport{ID: id, Failed: true}
	}
	return os.Remove(pending)
}

func (u *agentUpdater) confirm() error {
	if err := atomicWrite(filepath.Join(u.dir, "agent-current"), []byte(u.trial)); err != nil {
		return err
	}
	_ = os.Remove(filepath.Join(u.dir, "agent-pending"))
	if u.report.ID != "" {
		_ = os.Remove(u.path(u.report.ID))
	}
	u.report = UpdateReport{ID: u.trial}
	u.trial = ""
	return nil
}

func (u *agentUpdater) install(ctx context.Context, update AgentUpdate) error {
	if !updateID.MatchString(update.ID) || update.ID == u.report.ID {
		return errors.New("invalid agent update ID")
	}
	archive := AgentArchive(update.Tag, runtime.GOOS+"-"+runtime.GOARCH)
	if archive == "" {
		return errors.New("invalid agent release tag")
	}
	url := "https://github.com/derDeno/runrs-runr/releases/download/" + update.Tag + "/" + archive
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	// Never use the enrolled mTLS client for a release download.
	client := http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) > 5 || req.URL.Scheme != "https" ||
			(req.URL.Host != "github.com" && !strings.HasSuffix(req.URL.Host, ".githubusercontent.com")) {
			return http.ErrUseLastResponse
		}
		return nil
	}}
	res, err := client.Do(req)
	if err != nil {
		return errors.New("agent release download failed")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("agent release download returned %d", res.StatusCode)
	}
	path := u.path(update.ID)
	if err := stageAgent(path, res.Body, update.Digest); err != nil {
		return err
	}
	defer os.Remove(path) // exec only returns on failure
	// An older binary without the update flag would fail on every boot.
	if err := exec.CommandContext(ctx, path, "-self-update", "-version").Run(); err != nil {
		return fmt.Errorf("agent release failed startup check: %w", err)
	}
	if err := atomicWrite(filepath.Join(u.dir, "agent-pending"), []byte(update.ID)); err != nil {
		return err
	}
	defer os.Remove(filepath.Join(u.dir, "agent-pending"))
	return execAgent(path)
}

func stageAgent(path string, src io.Reader, digest string) error {
	archive, err := os.CreateTemp(filepath.Dir(path), ".agent-*.tar.gz")
	if err != nil {
		return err
	}
	defer os.Remove(archive.Name())
	defer archive.Close()
	const maxArchive = 64 << 20
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(archive, hash), io.LimitReader(src, maxArchive+1))
	if err != nil || n > maxArchive || fmt.Sprintf("sha256:%x", hash.Sum(nil)) != digest {
		return errors.New("invalid agent download size or SHA-256 checksum")
	}
	if _, err := archive.Seek(0, io.SeekStart); err != nil {
		return err
	}
	z, err := gzip.NewReader(archive)
	if err != nil {
		return err
	}
	defer z.Close()
	reader := tar.NewReader(z)
	header, err := reader.Next()
	if err != nil || header.Name != "runrs-runr-agent" || header.Typeflag != tar.TypeReg ||
		header.Size <= 0 || header.Size > 128<<20 {
		return errors.New("invalid agent archive")
	}
	out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, reader)
	if err == nil {
		if _, end := reader.Next(); end != io.EOF {
			err = errors.New("unexpected agent archive contents")
		}
	}
	if err = errors.Join(err, out.Sync(), out.Close()); err != nil {
		_ = os.Remove(path)
	}
	return err
}
