package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/derDeno/runrs-runr/internal/admin"
	"github.com/derDeno/runrs-runr/internal/buildinfo"
	"github.com/derDeno/runrs-runr/internal/control"
	"github.com/derDeno/runrs-runr/internal/diagnostics"
	"github.com/derDeno/runrs-runr/internal/github"
	"github.com/derDeno/runrs-runr/internal/host"
	"github.com/derDeno/runrs-runr/internal/scheduler"
	"github.com/derDeno/runrs-runr/internal/simulation"
	"github.com/derDeno/runrs-runr/internal/state"
)

func main() {
	addr := flag.String("listen", "127.0.0.1:8080", "private HTTP listen address")
	adminOrigin := flag.String("admin-origin", "", "private HTTPS origin of the administration interface")
	webhookAddr := flag.String("webhook-listen", "127.0.0.1:8081", "GitHub webhook listener address")
	githubConfig := flag.String("github-config", "", "GitHub observer settings file")
	pilotConfig := flag.String("pilot-config", "", "explicit opt-in settings file for pilot JIT scheduling")
	hostAddr := flag.String("host-listen", "", "TLS listener address for Linux host agents")
	hostCA := flag.String("host-ca", "", "PEM certificate for the agent CA")
	hostCAKey := flag.String("host-ca-key", "", "PEM private key for the agent CA")
	hostCert := flag.String("host-cert", "", "PEM TLS certificate for the host listener")
	hostKey := flag.String("host-key", "", "PEM TLS private key for the host listener")
	data := flag.String("data", "data", "persistent state directory")
	version := flag.Bool("version", false, "print build version and exit")
	flag.Parse()
	if *version {
		fmt.Println("runrs-runr-controller", buildinfo.Current())
		return
	}
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := run(ctx, *addr, *adminOrigin, *webhookAddr, *githubConfig, *pilotConfig, *data, hostListener{
		*hostAddr, *hostCA, *hostCAKey, *hostCert, *hostKey,
	})
	if err != nil {
		logger.Error("runrs-runr-controller failed", "error", err)
		os.Exit(1)
	}
}

type endpoint struct {
	handler http.Handler
	tls     *tls.Config
}

type hostListener struct{ address, ca, caKey, cert, key string }

func run(ctx context.Context, adminAddr, adminOrigin, webhookAddr, githubConfig, pilotConfig, data string, hosts hostListener) error {
	if pilotConfig != "" && (githubConfig == "" || hosts.address == "") {
		return errors.New("pilot scheduling requires the GitHub observer and the host listener")
	}
	lock, err := state.LockController(data)
	if err != nil {
		return err
	}
	defer lock.Close()
	logger, logs, err := diagnostics.Open(data, "controller")
	if err != nil {
		return err
	}
	defer logs.Close()
	logger.Info("controller starting", "build", buildinfo.Current())
	routes := make(map[string]endpoint)
	var registry *host.Registry
	var controller *host.Controller
	if hosts.address != "" {
		if hosts.address == adminAddr || (githubConfig != "" && hosts.address == webhookAddr) {
			return errors.New("host listener requires a separate address")
		}
		authority, err := host.LoadAuthority(hosts.ca, hosts.caKey)
		if err != nil {
			return err
		}
		cert, err := tls.LoadX509KeyPair(hosts.cert, hosts.key)
		if err != nil {
			return err
		}
		registry, err = host.OpenRegistry(ctx, filepath.Join(data, "hosts.db"))
		if err != nil {
			return err
		}
		defer registry.Close()
		controller = host.NewController(registry, authority)
		routes[hosts.address] = endpoint{controller.Handler(), authority.TLS(cert)}
	}
	if githubConfig != "" {
		return runObserver(ctx, adminAddr, adminOrigin, webhookAddr, data, githubConfig, pilotConfig, registry, controller, logger, routes)
	}
	return runSimulation(ctx, adminAddr, data, logger, routes)
}

func runSimulation(ctx context.Context, addr, data string, logger *slog.Logger, routes map[string]endpoint) error {
	store, err := simulation.Open(ctx, filepath.Join(data, "state.db"))
	if err != nil {
		return err
	}
	defer store.Close()
	if err := store.Import(ctx, simulation.Fixture{}); err != nil {
		return err
	}
	controller := simulation.Controller{Store: store, Log: logger}
	routes[addr] = endpoint{handler: controller.Handler()}
	return serve(ctx, logger, routes)
}

func runObserver(ctx context.Context, adminAddr, adminOrigin, webhookAddr, data, config, pilotConfig string,
	registry *host.Registry, relay *host.Controller, logger *slog.Logger, routes map[string]endpoint) error {
	if adminAddr == webhookAddr {
		return errors.New("admin and webhook listeners must have distinct addresses")
	}
	settings, err := github.LoadSettings(config)
	if err != nil {
		return err
	}
	observer, err := github.Open(ctx, filepath.Join(data, "github.db"), settings, logger)
	if err != nil {
		return err
	}
	defer observer.Close()
	operator, err := control.Open(ctx, filepath.Join(data, "control.db"))
	if err != nil {
		return err
	}
	defer operator.Close()
	observer.SetOperator(operator)
	adminOptions := admin.Options{Origin: adminOrigin, Observer: observer, Store: operator, Hosts: registry, Logger: logger}
	background, cancel := context.WithCancel(ctx)
	defer cancel()
	if pilotConfig != "" {
		conf, err := scheduler.Load(pilotConfig)
		if err != nil {
			return err
		}
		pilot, err := observer.Pilot(conf.Installations, conf.ProfileNames())
		if err != nil {
			return err
		}
		planner, err := scheduler.Open(ctx, filepath.Join(data, "pilot.db"), conf, pilot, registry, relay, logger)
		if err != nil {
			return err
		}
		planner.SetOperator(operator)
		adminOptions.Scheduler, adminOptions.Pilot = planner, conf
		relay.SetStartGate(func(ctx context.Context, revision int64) bool {
			policy, err := operator.Read(ctx)
			return err == nil && !policy.StartsPaused && policy.Revision == revision
		})
		relay.SetCacheRules(func(ctx context.Context, name string) (host.CacheRules, error) {
			policy, err := operator.Read(ctx)
			if err != nil {
				return host.CacheRules{}, err
			}
			whole := policy.Hosts[name]
			rules := host.CacheRules{
				Host:     host.CacheLimit{Bytes: whole.CacheBytes, Hours: whole.CacheHours, DiskReserve: whole.ReserveDisk},
				Profiles: make(map[string]host.CacheLimit),
			}
			for _, profile := range conf.ProfileNames() {
				general, local := policy.Profiles[profile], policy.HostProfiles[name][profile]
				limit := host.CacheLimit{Bytes: general.CacheBytes, Hours: general.CacheHours,
					DiskReserve: general.ReserveDisk + local.ReserveDisk}
				if local.CacheBytes > 0 && (limit.Bytes == 0 || local.CacheBytes < limit.Bytes) {
					limit.Bytes = local.CacheBytes
				}
				if local.CacheHours > 0 && (limit.Hours == 0 || local.CacheHours < limit.Hours) {
					limit.Hours = local.CacheHours
				}
				rules.Profiles[profile] = limit
			}
			return rules, nil
		})
		observer.SetAssignmentView(planner.View)
		observer.SetPlacementView(planner.Placement)
		scheduled := make(chan struct{})
		go func() {
			defer close(scheduled)
			planner.Run(background)
		}()
		defer func() {
			cancel()
			<-scheduled
			_ = planner.Close()
		}()
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		observer.Background(background)
	}()
	defer func() {
		cancel()
		<-done
	}()
	private, err := admin.New(adminOptions)
	if err != nil {
		return err
	}
	routes[adminAddr] = endpoint{handler: private.Handler()}
	routes[webhookAddr] = endpoint{handler: observer.WebhookHandler()}
	return serve(ctx, logger, routes)
}

func serve(ctx context.Context, logger *slog.Logger, routes map[string]endpoint) error {
	listeners := make(map[string]net.Listener, len(routes))
	for addr := range routes {
		listener, err := net.Listen("tcp", addr)
		if err != nil {
			for _, opened := range listeners {
				_ = opened.Close()
			}
			return err
		}
		if routes[addr].tls != nil {
			listener = tls.NewListener(listener, routes[addr].tls)
		}
		listeners[addr] = listener
	}
	exits := make(chan error, len(routes))
	var servers []*http.Server
	for addr, endpoint := range routes {
		server := &http.Server{
			Handler:           endpoint.handler,
			ReadHeaderTimeout: 3 * time.Second,
			ReadTimeout:       4 * time.Second,
			WriteTimeout:      9 * time.Second,
			IdleTimeout:       30 * time.Second,
		}
		servers = append(servers, server)
		go func() { exits <- server.Serve(listeners[addr]) }()
		logger.Info("controller listening", "address", listeners[addr].Addr().String())
	}
	var result error
	select {
	case err := <-exits:
		if !errors.Is(err, http.ErrServerClosed) {
			result = err
		}
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, server := range servers {
		if err := server.Shutdown(shutdown); err != nil {
			_ = server.Close()
			result = errors.Join(result, err)
		}
	}
	return result
}
