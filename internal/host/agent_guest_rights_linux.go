package host

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

const guestDockerHost = "unix:///run/docker.sock"

var errGuestRights = errors.New("native guest rights do not match the configured trust class")

// A template can expose exactly one local Docker socket group. The guest
// service always starts without effective capabilities and as a non-root user.
func guestProcessAllowed(t GuestTrust, status string, uid, gid int, groups []int, dockerGID int) bool {
	if !t.Valid() || uid <= 0 || gid <= 0 || !strings.Contains(status, "\nCapEff:\t0000000000000000\n") {
		return false
	}
	nnp := "1"
	if t.Sudo() {
		nnp = "0"
	}
	if !strings.Contains(status, "\nNoNewPrivs:\t"+nnp+"\n") {
		return false
	}
	if t.Docker() != (dockerGID > 0) {
		return false
	}
	for _, g := range groups {
		if g != gid && (!t.Docker() || g != dockerGID) {
			return false
		}
	}
	return true
}

func verifyGuestRights(ctx context.Context, t GuestTrust) error {
	raw, err := os.ReadFile("/proc/self/status")
	groups, ge := os.Getgroups()
	if err != nil || ge != nil {
		return errGuestRights
	}
	dockerGID := -1
	socket, err := os.Lstat("/run/docker.sock")
	if t.Docker() {
		if err != nil || socket.Mode()&os.ModeSocket == 0 || socket.Mode().Perm()&0007 != 0 {
			return errGuestRights
		}
		st, ok := socket.Sys().(*syscall.Stat_t)
		if !ok || st.Uid != 0 {
			return errGuestRights
		}
		dockerGID = int(st.Gid)
	} else if !os.IsNotExist(err) {
		return errGuestRights
	}
	// Also reject an alternate socket at /var/run, even on nonstandard images.
	alt, err := os.Stat("/var/run/docker.sock")
	if t.Docker() && (err != nil || !os.SameFile(socket, alt)) || !t.Docker() && !os.IsNotExist(err) {
		return errGuestRights
	}
	if !guestProcessAllowed(t, string(raw), os.Geteuid(), os.Getegid(), groups, dockerGID) {
		return errGuestRights
	}
	probe, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	run := func(path string, args ...string) (string, error) {
		cmd := exec.CommandContext(probe, path, args...)
		cmd.Env = []string{"PATH=/usr/local/bin:/usr/bin:/bin", "LANG=C", "HOME=/opt/runrs-runr"}
		cmd.WaitDelay = time.Second
		out, e := cmd.Output()
		return strings.TrimSpace(string(out)), e
	}
	if t.Docker() {
		conn, e := (&net.Dialer{}).DialContext(probe, "unix", "/run/docker.sock")
		if e != nil {
			return errGuestRights
		}
		conn.Close()
		version, e := run("/usr/bin/docker", "--host", guestDockerHost, "version", "--format", "{{.Server.Version}}")
		if e != nil || version == "" {
			return errGuestRights
		}
	}
	if t.Sudo() {
		uid, e := run("/usr/bin/sudo", "-n", "--", "/usr/bin/id", "-u")
		if e != nil || uid != "0" {
			return errGuestRights
		}
	}
	return nil
}
