package main

import (
	"context"
	"crypto/tls"
	"errors"
	"log/slog"
	"net"
	"path/filepath"
	"time"

	"github.com/derDeno/runrs-runr/internal/bootstrap"
	"github.com/derDeno/runrs-runr/internal/control"
	"github.com/derDeno/runrs-runr/internal/github"
	"github.com/derDeno/runrs-runr/internal/host"
	"github.com/derDeno/runrs-runr/internal/pool"
	"github.com/derDeno/runrs-runr/internal/provider/proxmox"
	"github.com/derDeno/runrs-runr/internal/scheduler"
)

func runNativePilot(ctx context.Context, journal pool.Clones, c *proxmox.Client, p proxmox.Preview, pinned proxmox.Machine, job pool.PilotClone, cfg pveConfig, data, mode string) error {
	return runIsolatedPilot(ctx, journal, job, nativeConfig{cfg.Native, cfg.Bootstrap}, data, mode, nil, func(ctx context.Context) error {
		_, err := c.VerifyAction(ctx, p, pinned, "stop")
		return err
	}, func(cert tls.Certificate, observer *github.Observer, operator *control.Store, gh *github.Pilot) error {
		return nativeSession(ctx, journal, c, p, pinned, job, cfg, data, cert, observer, operator, gh, nil)
	})
}

type nativeConfig struct {
	Native    scheduler.GuestConfig
	Bootstrap bootstrapConfig
}
type guestChecks struct {
	mac      func(context.Context) (string, error)
	identity func(context.Context) (bootstrap.Identity, error)
	locked   func(context.Context) (bool, error)
	running  func(context.Context) error
}

func runIsolatedPilot(ctx context.Context, journal pool.Clones, job pool.PilotClone, cfg nativeConfig, data, mode string, validate func(github.Settings) error, verifyStopped func(context.Context) error, session func(tls.Certificate, *github.Observer, *control.Store, *github.Pilot) error) error {
	n := cfg.Native
	if n.Manifest.Trust != "" {
		return errGuestTrust
	}
	if err := n.Validate(); err != nil {
		return err
	}
	settings, err := github.LoadSettings(n.GitHubConfig)
	if err != nil {
		return errors.New("invalid native GitHub configuration")
	}
	if len(settings.Apps) != 1 || len(settings.Apps[0].Installations) != 1 || settings.Apps[0].Installations[0].ID != n.InstallationID {
		return errors.New("native pilot requires one dedicated installation")
	}
	if validate != nil {
		if err := validate(settings); err != nil {
			return err
		}
	}
	operator, err := control.Open(ctx, filepath.Join(data, "control.db"))
	if err != nil {
		return err
	}
	defer operator.Close()
	observer, err := github.Open(ctx, filepath.Join(data, "github.db"), settings, slog.Default())
	if err != nil {
		return err
	}
	defer observer.Close()
	observer.SetOperator(operator)
	gh, err := observer.Pilot([]int64{n.InstallationID}, []string{n.Profile})
	if err != nil {
		return err
	}
	if mode == "reconcile" {
		if err := verifyStopped(ctx); err != nil {
			return err
		}
		pilot, err := scheduler.NewGuestPilot(journal.DB, operator, gh, n, host.GuestBinding{InstanceID: job.InstanceID, Generation: job.Generation}, nil)
		if err != nil {
			return err
		}
		return pilot.ReconcileStopped(ctx)
	}
	var ready bool
	if err := journal.DB.QueryRowContext(ctx, `SELECT consumed_at IS NULL AND NOT EXISTS(SELECT 1 FROM vm_guest_access WHERE instance_id=vm_instances.instance_id) AND NOT EXISTS(SELECT 1 FROM reservations WHERE phase!='closed') FROM vm_instances WHERE instance_id=?`, job.InstanceID).Scan(&ready); err != nil {
		return err
	}
	if !ready {
		return errors.New("guest consumed or reservation still open")
	}
	cert, err := tls.LoadX509KeyPair(cfg.Bootstrap.CertFile, cfg.Bootstrap.KeyFile)
	if err != nil || cfg.Bootstrap.Listen == "" {
		return errors.New("native guest requires bootstrap TLS settings")
	}
	background, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); observer.Background(background) }()
	defer func() { cancel(); <-done }()
	return session(cert, observer, operator, gh)
}

func nativeSession(ctx context.Context, journal pool.Clones, c *proxmox.Client, p proxmox.Preview, pinned proxmox.Machine, job pool.PilotClone, cfg pveConfig, data string, cert tls.Certificate, observer *github.Observer, operator *control.Store, gh *github.Pilot, view *webGuest) error {
	automated := view != nil && view.access != nil
	readIdentity := func(ctx context.Context) (bootstrap.Identity, error) {
		if !automated {
			return c.GuestIdentity(ctx, p, pinned)
		}
		return view.access.read(ctx, c, pinned, func() error { return guestAccessGuard(ctx, operator, view, cfg.Native.InstallationID) })
	}
	checkRights := func(ctx context.Context) (bool, error) {
		if automated {
			if err := view.access.acl.CheckRemoved(ctx); err != nil {
				return false, err
			}
			return true, nil
		}
		return c.GuestFilesLocked(ctx, p.Target.VMID)
	}
	return serveBoundGuest(ctx, journal, job, nativeConfig{cfg.Native, cfg.Bootstrap}, data, cert, observer, operator, gh, view, guestChecks{mac: func(ctx context.Context) (string, error) { return c.GuestMAC(ctx, p, pinned) }, identity: readIdentity, locked: checkRights, running: func(ctx context.Context) error {
		_, err := c.VerifyAction(ctx, p, pinned, "start")
		return err
	}})
}

func serveBoundGuest(ctx context.Context, journal pool.Clones, job pool.PilotClone, cfg nativeConfig, data string, cert tls.Certificate, observer *github.Observer, operator *control.Store, gh *github.Pilot, view *webGuest, checks guestChecks) error {
	n := cfg.Native
	admit := ctx
	if view != nil {
		n.PickupTimeout = time.Duration(view.limits.Pickup) * time.Second
		n.JobTimeout = time.Duration(view.limits.Job) * time.Second
		if until, _ := view.limits.AdmissionDeadline("running", job.Created, job.Prepared, job.Started); until != 0 {
			var cancel context.CancelFunc
			admit, cancel = context.WithDeadline(ctx, time.UnixMilli(until))
			defer cancel()
			if err := admit.Err(); err != nil {
				return err
			}
		}
	}
	id, err := checks.identity(admit)
	if err != nil {
		return err
	}
	registry, err := host.OpenRegistry(ctx, filepath.Join(data, "hosts.db"))
	if err != nil {
		return err
	}
	defer registry.Close()
	accept := acceptNative
	if view != nil && view.listener != nil {
		accept = view.listener.accept
	}
	conn, err := accept(admit, cfg.Bootstrap.Listen, cert, id)
	if err != nil {
		return err
	}
	defer conn.Close()
	interrupt := context.AfterFunc(ctx, func() { conn.Close() })
	defer interrupt()
	current, err := checks.identity(admit)
	if err != nil {
		return err
	}
	if !id.Key.Equal(current.Key) || current.UUID != id.UUID {
		return bootstrap.ErrIdentity
	}
	expiry := conn.ConnectionState().PeerCertificates[0].NotAfter
	if limit := time.Now().Add(5 * time.Minute); expiry.After(limit) {
		expiry = limit
	}
	// The single-use binding also gates the last check before JIT delivery.
	// The running session retains its independent context after launch.
	if limit, ok := admit.Deadline(); ok && limit.Before(expiry) {
		expiry = limit
	}
	binding, err := registry.BindGuest(admit, job.InstanceID, job.Generation, job.RequestID, id, expiry)
	if err != nil {
		return err
	}
	defer func() {
		if err := registry.RevokeGuest(context.WithoutCancel(ctx), job.InstanceID, job.Generation); err != nil {
			slog.Error("failed to revoke native guest binding", "instance", job.InstanceID)
		}
	}()
	pilot, err := scheduler.NewGuestPilot(journal.DB, operator, gh, n, binding, func(ctx context.Context) error {
		if view != nil && view.blocked.Load() {
			return errVMConflict
		}
		if err := checks.running(ctx); err != nil {
			return err
		}
		if view != nil && view.check != nil && view.check.Spec.Checks.Network {
			if checks.mac == nil || view.check.ExpectedMAC == "" {
				return errVMConflict
			}
			mac, err := checks.mac(ctx)
			if err != nil || mac != view.check.ExpectedMAC {
				return errVMConflict
			}
		}
		locked, err := checks.locked(ctx)
		if err != nil {
			return err
		}
		if !locked {
			return errors.New("guest file access still enabled")
		}
		active, err := registry.GuestActive(ctx, binding)
		if err != nil {
			return err
		}
		if !active {
			return bootstrap.ErrIdentity
		}
		if view != nil && view.blocked.Load() {
			return errVMConflict
		}
		return nil
	})
	if err != nil {
		return err
	}
	if view != nil {
		view.bound.Store(true)
		if _, err := journal.DB.ExecContext(admit, "UPDATE vm_instances SET guest_bound_at=coalesce(guest_bound_at,?) WHERE instance_id=? AND generation=? AND state='running'", time.Now().UnixMilli(), job.InstanceID, job.Generation); err != nil {
			slog.Warn("could not record guest binding time", "instance", job.InstanceID)
		}
		if view.access == nil && !view.local {
			view.progress.Store("Remove guest file access")
		}
	}
	slog.Info("native guest bound", "instance", binding.InstanceID, "generation", binding.Generation, "fingerprint", binding.Fingerprint)
	stream := host.NewGuestStream(conn)
	if err := waitGuestLock(admit, stream, binding.ExpiresAt, checks.locked); err != nil {
		return err
	}
	if view != nil && view.check != nil {
		view.progress.Store("Checking template")
		if view.check.Spec.Checks.Network && checks.mac != nil {
			if mac, e := checks.mac(admit); e == nil {
				view.check.ExpectedMAC = mac
			}
		}
		err := view.check.run(admit, stream, journal.DB, job, n.Manifest)
		if err != nil || view.check.Test {
			return err
		}
	}
	slog.Info("guest file access removed, waiting for native job", "instance", binding.InstanceID)
	if view != nil {
		view.progress.Store("Guest connected")
	}
	return serveNative(ctx, stream, pilot, view, func(ctx context.Context) error { return observer.RefreshPilot(ctx, n.InstallationID) })
}

func acceptNative(ctx context.Context, address string, cert tls.Certificate, id bootstrap.Identity) (*tls.Conn, error) {
	ln, err := net.Listen("tcp", address)
	if err != nil {
		return nil, err
	}
	defer ln.Close()
	wait, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	stop := context.AfterFunc(wait, func() { ln.Close() })
	defer stop()
	config := guestTLS(cert, id)
	config.NextProtos = []string{bootstrap.DiagnosticProtocol, bootstrap.NativeProtocol}
	for {
		raw, err := ln.Accept()
		if err != nil {
			return nil, errors.New("native guest connection unavailable")
		}
		conn := tls.Server(raw, config)
		handshake, finish := context.WithTimeout(wait, 5*time.Second)
		err = conn.HandshakeContext(handshake)
		finish()
		if err == nil && bootstrap.IsNativeProtocol(conn.ConnectionState().NegotiatedProtocol) {
			return conn, nil
		}
		raw.Close()
	}
}

func serveNative(ctx context.Context, stream *host.GuestStream, pilot *scheduler.GuestPilot, view *webGuest, refresh func(context.Context) error) error {
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		pilot.EndDiagnostics(cleanup)
		if err := pilot.AbortCacheCheck(cleanup); err != nil {
			slog.Warn("guest cache check cleanup incomplete")
		}
	}()
	refreshed := false
	receiveTimeout := 15 * time.Second
	for {
		var report host.GuestReport
		if err := stream.Receive(&report, receiveTimeout); err != nil {
			return err
		}
		if view != nil {
			view.seen.Store(time.Now().UnixMilli())
			if view.blocked.Load() && report.ID == "" {
				return errVMConflict
			}
		}
		work, cancel := context.WithTimeout(ctx, 25*time.Second)
		if report.Phase == host.Exited && !refreshed {
			refreshed = true
			final, finish := context.WithTimeout(work, 8*time.Second)
			if err := refresh(final); err != nil {
				slog.Warn("final GitHub job refresh incomplete")
			}
			finish()
		}
		reply, err := pilot.Poll(work, report)
		cancel()
		if err != nil {
			return err
		}
		if err := stream.Send(reply); err != nil {
			return err
		}
		receiveTimeout = 15 * time.Second
		if a := reply.Assignment; view != nil && a != nil && (a.Action == host.Cancel || a.Action == host.Stop) {
			view.progress.Store("Waiting for runner shutdown")
			if view.limits.Abort > 0 {
				receiveTimeout = time.Duration(view.limits.Abort) * time.Second
			}
		}
		if reply.Finished {
			if report.ExitCode != 0 {
				return errors.New("native runner failed or was canceled")
			}
			return nil
		}
	}
}

func waitGuestLock(ctx context.Context, stream *host.GuestStream, expiry time.Time, check func(context.Context) (bool, error)) error {
	wait, cancel := context.WithDeadline(ctx, expiry)
	defer cancel()
	for {
		var report host.GuestReport
		if err := stream.Receive(&report, 15*time.Second); err != nil {
			return err
		}
		if report.ID != "" || report.Phase != "" {
			return errors.New("expected idle native guest")
		}
		locked, err := check(wait)
		if err != nil {
			return err
		}
		if err := wait.Err(); err != nil {
			return err
		}
		if err := stream.Send(host.GuestReply{}); err != nil {
			return err
		}
		if locked {
			return nil
		}
	}
}
