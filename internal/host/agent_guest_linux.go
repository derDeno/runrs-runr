package host

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/derDeno/runrs-runr/internal/bootstrap/guest"
	"github.com/derDeno/runrs-runr/internal/buildinfo"
)

const guestDir = "/opt/runrs-runr/runner"

func RunNativeGuest(ctx context.Context, origin, ca string) error {
	return RunNativeGuestWithTrust(ctx, origin, ca, "")
}
func RunNativeGuestWithTrust(ctx context.Context, origin, ca string, trust GuestTrust) error {
	if err := verifyGuestRights(ctx, trust); err != nil {
		return err
	}
	for _, path := range []string{"/run/podman/podman.sock", filepath.Join(guestDir, ".runner"), filepath.Join(guestDir, ".credentials"), filepath.Join(guestDir, "_work")} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			return errors.New("native guest requires a clean runner without container sockets")
		}
	}
	probe, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := guestCommand(probe, guestDir, "--version")
	version, err := cmd.Output()
	if err != nil || len(version) > 128 || strings.TrimSpace(string(version)) == "" {
		return errors.New("runner version check failed")
	}
	manifest := GuestManifest{Trust: trust, OS: runtime.GOOS, Arch: runtime.GOARCH, AgentVersion: buildinfo.Current().Version, RunnerVersion: strings.TrimSpace(string(version)), RunnerDir: guestDir}
	return guest.Native(ctx, origin, ca, func(c net.Conn) error { return runGuestSession(ctx, c, manifest) })
}

func guestCommand(ctx context.Context, dir, arg string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, filepath.Join(dir, "bin", "Runner.Listener"), arg)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=" + filepath.Dir(dir), "LANG=C.UTF-8"}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	return cmd
}

type guestProcess struct {
	cmd  *exec.Cmd
	done chan int
}

func (p *guestProcess) stop() int {
	pid := p.cmd.Process.Pid
	_ = syscall.Kill(-pid, syscall.SIGTERM)
	select {
	case code := <-p.done:
		return code
	case <-time.After(5 * time.Second):
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		return <-p.done
	}
}

func runGuestSession(ctx context.Context, c net.Conn, manifest GuestManifest) error {
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	stream := NewGuestStream(c)
	report := GuestReport{Manifest: manifest, Docker: manifest.Trust.Docker(), Sudo: manifest.Trust.Sudo()}
	var timezone string
	var process *guestProcess
	var logs *runnerLogs
	defer func() {
		if process != nil {
			process.stop()
		}
	}()
	var profile string
	var cacheEnv []string
	var cacheBlocked, probed bool
	for {
		if process != nil {
			select {
			case report.ExitCode = <-process.done:
				process = nil
				report.Phase = Exited
			default:
			}
		}
		if logs != nil {
			report.Diagnostics = logs.sample(report.Phase == Exited)
		}
		res, err := resources(nil, manifest.RunnerDir)
		if err != nil {
			return err
		}
		report.CPUs, report.FreeRAM, report.TotalRAM, report.FreeDisk = res.CPUs, res.FreeRAM, res.TotalRAM, res.Disks[0].FreeBytes
		if err := stream.Send(report); err != nil {
			return err
		}
		var reply GuestReply
		if err := stream.Receive(&reply, 40*time.Second); err != nil {
			return err
		}
		if !reply.Checks.Valid() || reply.Checks != (GuestChecks{}) && !reply.Probe {
			return errors.New("invalid guest checks")
		}
		if reply.Timezone != "" && (!reply.Probe || !ValidGuestTimezone(reply.Timezone)) {
			return errors.New("invalid guest timezone")
		}
		wasProbe := report.Probe != nil
		report.Probe = nil
		if reply.Probe || reply.ProbeDone {
			if reply.Finished || reply.Assignment != nil || reply.Cache != nil || report.ID != "" || reply.Probe == reply.ProbeDone || reply.Probe && probed || reply.ProbeDone && !wasProbe {
				return errors.New("unexpected template check")
			}
			if reply.ProbeDone {
				return nil
			}
			probed = true
			timezone = reply.Timezone
			report.Probe = probeTemplate(manifest.RunnerDir)
			report.Probe.Timezone = timezone
			report.Probe.Validation = validateGuest(ctx, reply.Checks, manifest.RunnerDir, c.LocalAddr())
			continue
		}
		report.CacheResult = ""
		if policy := reply.Cache; policy != nil {
			if reply.Finished || reply.Assignment != nil || report.ID != "" || policy.Mode == "" || !policy.Valid() {
				return errors.New("unexpected guest cache policy")
			}
			result, env := probeGuestCache(ctx, *policy, manifest.RunnerDir)
			report.CacheResult = result
			cacheEnv = env
			cacheBlocked = !policy.Allows(result)
			continue
		}
		if reply.Finished {
			if report.Phase != Exited || reply.Assignment != nil {
				return errors.New("unexpected guest completion")
			}
			if report.ExitCode != 0 {
				return errors.New("native runner exited unsuccessfully")
			}
			return nil
		}
		if a := reply.Assignment; a != nil {
			if manifest.Trust != "" && !probed {
				return errors.New("guest privileges require a template probe")
			}
			if cacheBlocked || !a.Valid() || report.ID != "" && (report.ID != a.ID || profile != a.Profile) {
				return errors.New("invalid guest assignment")
			}
			switch a.Action {
			case Prepare:
				if report.ID != "" {
					return errors.New("duplicate preparation")
				}
				if manifest.Trust != "" {
					if err := verifyGuestRights(ctx, manifest.Trust); err != nil {
						return err
					}
				}
				report.ID, report.Phase, profile = a.ID, Prepared, a.Profile
			case Start:
				if report.Phase != Prepared {
					return errors.New("unexpected runner launch")
				}
				if stream.diagnosticsEnabled() {
					logs = newRunnerLogs(manifest.RunnerDir)
				}
				cmd := guestCommand(context.Background(), manifest.RunnerDir, "run")
				if timezone != "" {
					cmd.Env = append(cmd.Env, "TZ="+timezone)
				}
				if manifest.Trust.Docker() {
					cmd.Env = append(cmd.Env, "DOCKER_HOST="+guestDockerHost)
				}
				cmd.Env = append(cmd.Env, cacheEnv...)
				cmd.Env = append(cmd.Env, "ACTIONS_RUNNER_INPUT_JITCONFIG="+a.JIT)
				if err := cmd.Start(); err != nil {
					if logs != nil {
						logs.flags |= DiagLaunch
					}
					report.Phase, report.ExitCode = Exited, 125
					continue
				}
				cmd.Env = nil
				done := make(chan int, 1)
				process = &guestProcess{cmd, done}
				go func() { done <- nativeExitCode(cmd.Wait()) }()
				report.Phase = Running
			case Cancel, Stop:
				if report.ID == "" {
					report.ID, profile = a.ID, a.Profile
				}
				if process != nil {
					process.stop()
					process = nil
				}
				report.Phase, report.ExitCode = Exited, 143
			default:
				return errors.New("unknown guest command")
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

func probeTemplate(dir string) *TemplateProbe {
	has := func(tool string) bool {
		for _, base := range []string{"/usr/local/bin", "/usr/bin", "/bin"} {
			if _, err := exec.LookPath(filepath.Join(base, tool)); err == nil {
				return true
			}
		}
		return false
	}
	hash := func(path string) string {
		f, err := os.Open(path)
		if err != nil {
			return ""
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > 512<<20 {
			return ""
		}
		h := sha256.New()
		if n, e := io.Copy(h, io.LimitReader(f, info.Size()+1)); e != nil || n != info.Size() {
			return ""
		}
		return fmt.Sprintf("%x", h.Sum(nil))
	}
	p := &TemplateProbe{Git: has("git"), Curl: has("curl"), JQ: has("jq"), Tar: has("tar"), Unzip: has("unzip"), Node: has("node"),
		AgentSHA256: hash("/proc/self/exe"), RunnerSHA256: hash(filepath.Join(dir, "bin", "Runner.Listener"))}
	if f, err := os.CreateTemp(dir, ".rr-probe-"); err == nil {
		_, writeErr := f.WriteString("ok")
		closeErr := f.Close()
		p.Writable = os.Remove(f.Name()) == nil && writeErr == nil && closeErr == nil
	}
	p.Unix = time.Now().Unix()
	return p
}
