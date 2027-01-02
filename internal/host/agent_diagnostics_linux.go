package host

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// The job controls its filesystem. Only inspect new runner log files, with
// bounded work per sample and no path or string returned to the controller.
type runnerLogs struct {
	dir    string
	before map[string]bool
	next   time.Time
	flags  GuestDiagnostics
	final  bool
}

func newRunnerLogs(dir string) *runnerLogs {
	l := &runnerLogs{dir: dir, before: map[string]bool{}, flags: DiagChecked}
	l.scan(true)
	return l
}

func (l *runnerLogs) sample(final bool) GuestDiagnostics {
	if !l.final && (final || !time.Now().Before(l.next)) {
		l.scan(false)
		l.next = time.Now().Add(30 * time.Second)
		l.final = final
	}
	return l.flags
}

func (l *runnerLogs) scan(baseline bool) {
	root, err := unix.Open(l.dir, unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_RDONLY, 0)
	if err != nil {
		l.flags |= DiagPartial
		if baseline {
			l.before = nil
		}
		return
	}
	defer unix.Close(root)
	const resolve = unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_XDEV
	fd, err := unix.Openat2(root, "_diag", &unix.OpenHow{Flags: unix.O_DIRECTORY | unix.O_RDONLY | unix.O_CLOEXEC, Resolve: resolve})
	if err != nil {
		if err != unix.ENOENT {
			l.flags |= DiagPartial
			if baseline {
				l.before = nil
			}
		}
		return
	}
	dir := os.NewFile(uintptr(fd), "_diag")
	defer dir.Close()
	names, err := dir.Readdirnames(65)
	if err != nil && err != io.EOF || len(names) > 64 || l.before == nil {
		l.flags |= DiagPartial
		if baseline {
			l.before = nil
		}
		return
	}
	slices.Sort(names)
	remaining := 8
	for _, name := range names {
		if !(strings.HasPrefix(name, "Runner_") || strings.HasPrefix(name, "Worker_")) || !strings.HasSuffix(name, ".log") {
			continue
		}
		if baseline {
			l.before[name] = true
			continue
		}
		if l.before[name] {
			continue
		}
		if remaining == 0 {
			l.flags |= DiagPartial
			break
		}
		remaining--
		l.flags |= readRunnerLog(fd, name)
	}
}

// Pin the inode before opening it for reading, including under rename races.
// O_PATH avoids opening a FIFO or device supplied by a job.
func readRunnerLog(dir int, name string) GuestDiagnostics {
	fd, err := unix.Openat2(dir, name, &unix.OpenHow{Flags: unix.O_PATH | unix.O_CLOEXEC, Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_XDEV})
	if err != nil {
		return DiagPartial
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 || st.Size < 0 {
		return DiagPartial
	}
	f, err := os.Open(fmt.Sprintf("/proc/self/fd/%d", fd))
	if err != nil {
		return DiagPartial
	}
	defer f.Close()
	const limit = 128 << 10
	flags := DiagFound
	if st.Size > limit {
		flags |= DiagPartial
	}
	data := make([]byte, min(st.Size, limit))
	if _, err = f.ReadAt(data, max(0, st.Size-limit)); err != nil {
		return flags | DiagPartial
	}
	for line := range bytes.Lines(data) {
		if !bytes.HasPrefix(line, []byte("[")) {
			continue
		}
		prefix, msg, ok := bytes.Cut(line, []byte("] "))
		if !ok || len(prefix) > 160 || !bytes.Contains(prefix, []byte(" ERR ")) {
			continue
		}
		flags |= classifyRunnerError(strings.ToLower(string(msg)))
	}
	return flags
}

func classifyRunnerError(msg string) GuestDiagnostics {
	switch {
	case strings.Contains(msg, "no space left on device"), strings.Contains(msg, "disk quota exceeded"):
		return DiagDisk
	case strings.Contains(msg, "outofmemoryexception"), strings.Contains(msg, "out of memory"), strings.Contains(msg, "cannot allocate memory"):
		return DiagMemory
	case strings.Contains(msg, "name resolution"), strings.Contains(msg, "no such host"), strings.Contains(msg, "name or service not known"):
		return DiagDNS
	case strings.Contains(msg, "certificate"), strings.Contains(msg, "ssl connection"), strings.Contains(msg, "tls handshake"):
		return DiagTLS
	case strings.Contains(msg, "permission denied"), strings.Contains(msg, "access is denied"), strings.Contains(msg, "unauthorized"), strings.Contains(msg, "forbidden"):
		return DiagAccess
	case strings.Contains(msg, "timed out"), strings.Contains(msg, "timeout"):
		return DiagTimeout
	case strings.Contains(msg, "connection refused"), strings.Contains(msg, "connection reset"), strings.Contains(msg, "network is unreachable"):
		return DiagConnection
	default:
		return DiagOther
	}
}
