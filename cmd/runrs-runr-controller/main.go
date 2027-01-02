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
	"sync"
	"syscall"
	"time"

	"github.com/derDeno/runrs-runr/internal/admin"
	"github.com/derDeno/runrs-runr/internal/buildinfo"
	"github.com/derDeno/runrs-runr/internal/control"
	"github.com/derDeno/runrs-runr/internal/diagnostics"
	"github.com/derDeno/runrs-runr/internal/github"
	"github.com/derDeno/runrs-runr/internal/host"
	"github.com/derDeno/runrs-runr/internal/pool"
	"github.com/derDeno/runrs-runr/internal/scheduler"
	"github.com/derDeno/runrs-runr/internal/simulation"
	"github.com/derDeno/runrs-runr/internal/state"
)

func main() {
	managed := flag.Bool("managed", false, "configure the controller from the web interface")
	pveCheck := flag.String("proxmox-check", "", "check one Proxmox target from a JSON file and exit (read-only)")
	pvePreview := flag.String("proxmox-preview", "", "preview one Proxmox full clone from JSON and exit (read-only)")
	pveClone := flag.String("proxmox-clone", "", "submit one explicitly approved full clone from JSON")
	pveStatus := flag.String("proxmox-status", "", "follow a journaled clone using the same JSON file")
	pveActions := map[string]*string{}
	for _, action := range []string{"configure", "resize", "start", "identify", "run", "reconcile", "stop", "force-stop", "delete"} {
		pveActions[action] = flag.String("proxmox-"+action, "", action+" a verified pilot VM using the approved JSON plan")
	}
	helper := flag.Bool("libvirt-helper", false, "serve one KVM request on stdin")
	libvirtFile := flag.String("libvirt-pilot", "", "KVM pilot JSON file")
	libvirtAction := flag.String("libvirt-action", "", "preview, clone, start, run, status, stop, reconcile or delete")
	approval := flag.String("approve-plan", "", "exact approval hash from provider preview")
	addr := flag.String("listen", "127.0.0.1:8080", "private HTTP listen address")
	publicHTTPS := flag.String("public-https-listen", "", "managed HTTPS listen address using Let's Encrypt (accepts its subscriber agreement)")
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
	if *helper {
		if flag.NFlag() != 1 || flag.NArg() != 0 || serveKVM(ctx, localRoot(), os.Stdin, os.Stdout, &managedServer{}) != nil {
			os.Exit(1)
		}
		return
	}
	modes := map[string]string{"check": *pveCheck, "preview": *pvePreview, "clone": *pveClone, "status": *pveStatus}
	for action, file := range pveActions {
		modes[action] = *file
	}
	var mode, path string
	for key, file := range modes {
		if file == "" {
			continue
		}
		if mode != "" {
			fmt.Fprintln(os.Stderr, "select one Proxmox command")
			os.Exit(2)
		}
		mode, path = key, file
	}
	if *libvirtFile != "" || *libvirtAction != "" {
		if mode != "" || *managed || *libvirtAction == "" || *libvirtFile == "" || *githubConfig != "" || *pilotConfig != "" || *hostAddr != "" || flag.NArg() != 0 {
			fmt.Fprintln(os.Stderr, "select a separate libvirt pilot file and action")
			os.Exit(2)
		}
		if err := runLibvirt(ctx, *libvirtFile, *libvirtAction, *data, *approval, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if mode != "" || *approval != "" {
		write := mode == "clone" || pveActions[mode] != nil
		if mode == "" || write != (*approval != "") || *managed || flag.NArg() != 0 {
			fmt.Fprintln(os.Stderr, "use -approve-plan for each Proxmox write and run separately from managed mode")
			os.Exit(2)
		}
		if err := runProxmox(ctx, mode, path, *data, *approval, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	var err error
	if *managed {
		if *githubConfig != "" || *pilotConfig != "" || *hostAddr != "" || *adminOrigin != "" {
			err = errors.New("managed setup and file-based configuration cannot be combined")
		} else {
			err = runManaged(ctx, *addr, *publicHTTPS, *data, logger)
		}
	} else if *publicHTTPS != "" {
		err = errors.New("public-https-listen requires managed mode")
	} else {
		err = run(ctx, *addr, *adminOrigin, *webhookAddr, *githubConfig, *pilotConfig, *data, hostListener{
			*hostAddr, *hostCA, *hostCAKey, *hostCert, *hostKey,
		})
	}
	if err != nil {
		logger.Error("runrs-runr-controller failed", "error", err)
		os.Exit(1)
	}
}

type endpoint struct {
	handler      http.Handler
	tls          *tls.Config
	listen       func(net.Listener) net.Listener
	readTimeout  time.Duration
	writeTimeout time.Duration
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
		routes[hosts.address] = endpoint{handler: controller.Handler(), tls: authority.TLS(cert)}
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
	var pilot scheduler.Config
	if pilotConfig != "" {
		pilot, err = scheduler.Load(pilotConfig)
		if err != nil {
			return err
		}
	}
	active, err := openRuntime(ctx, data, settings, pilot, registry, relay, admin.Options{Origin: adminOrigin, Logger: logger}, nil)
	if err != nil {
		return err
	}
	defer active.close()
	active.start()
	routes[adminAddr] = endpoint{handler: active.admin}
	routes[webhookAddr] = endpoint{handler: active.webhooks}
	return serve(ctx, logger, routes)
}

type runtime struct {
	observer           *github.Observer
	admin, webhooks    http.Handler
	hasActive          func(context.Context) (bool, error)
	hostActive         func(context.Context, string, int64) (bool, error)
	start, stop, close func()
}

func openRuntime(ctx context.Context, data string, settings github.Settings, conf scheduler.Config,
	registry *host.Registry, relay *host.Controller, options admin.Options, clones *pool.Clones) (_ runtime, result error) {
	logger := options.Logger
	observer, err := github.Open(ctx, filepath.Join(data, "github.db"), settings, logger)
	if err != nil {
		return runtime{}, err
	}
	operator, err := control.Open(ctx, filepath.Join(data, "control.db"))
	if err != nil {
		_ = observer.Close()
		return runtime{}, err
	}
	observer.SetOperator(operator)
	options.Observer, options.Store, options.Hosts = observer, operator, registry
	options.Relay = relay
	options.AgentRelease = func(ctx context.Context, platform string) (host.AgentUpdate, error) {
		release, err := resolveHostRelease(ctx, buildinfo.Current(), platform)
		return host.AgentUpdate{Tag: release.tag, Digest: release.agent.Digest}, err
	}
	active := runtime{observer: observer, webhooks: observer.WebhookHandler()}
	var workers sync.WaitGroup
	var planner *scheduler.Scheduler
	var cancel context.CancelFunc
	active.stop = func() {
		if cancel != nil {
			cancel()
			workers.Wait()
			cancel = nil
		}
	}
	lifetime, closeRuntime := context.WithCancel(ctx)
	options.Done = lifetime.Done()
	active.close = func() {
		closeRuntime()
		active.stop()
		if planner != nil {
			_ = planner.Close()
		} else if clones != nil && clones.DB != nil {
			_ = clones.DB.Close()
		}
		_ = observer.Close()
		_ = operator.Close()
	}
	defer func() {
		if result != nil {
			active.close()
		}
	}()
	if len(conf.Installations) > 0 && (len(conf.Hosts) > 0 || conf.VMOnly) {
		pilot, err := observer.Pilot(conf.Installations, conf.ProfileNames())
		if err != nil {
			return runtime{}, err
		}
		planner, err = scheduler.Open(ctx, filepath.Join(data, "pilot.db"), conf, pilot, registry, relay, logger)
		if err != nil {
			return runtime{}, err
		}
		planner.SetOperator(operator)
		options.Scheduler, options.Pilot = planner, conf
		active.hasActive = planner.HasReservations
		active.hostActive = planner.Active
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
	}
	if clones != nil {
		if planner != nil {
			clones.DB = planner.Store()
		} else {
			clones.DB, err = scheduler.OpenStore(ctx, filepath.Join(data, "pilot.db"))
			if err != nil {
				return runtime{}, err
			}
		}
	}
	private, err := admin.New(options)
	if err != nil {
		return runtime{}, err
	}
	active.admin = private.Handler()
	active.start = func() {
		var background context.Context
		background, cancel = context.WithCancel(ctx)
		if clones != nil {
			workers.Go(func() { reconcilePools(background, clones, logger, observer, operator) })
		}
		if planner != nil && !conf.VMOnly {
			workers.Go(func() { planner.Run(background) })
		}
		workers.Go(func() { observer.Background(background) })
	}
	return active, nil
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
		if routes[addr].listen != nil {
			listener = routes[addr].listen(listener)
		}
		listeners[addr] = listener
	}
	exits := make(chan error, len(routes))
	var servers []*http.Server
	for addr, endpoint := range routes {
		readHeaderTimeout, readTimeout := 3*time.Second, 4*time.Second
		if endpoint.readTimeout != 0 {
			readHeaderTimeout, readTimeout = endpoint.readTimeout, endpoint.readTimeout
		}
		timeout := endpoint.writeTimeout
		if timeout == 0 {
			timeout = 9 * time.Second
		}
		server := &http.Server{
			Handler:           endpoint.handler,
			ReadHeaderTimeout: readHeaderTimeout,
			ReadTimeout:       readTimeout,
			WriteTimeout:      timeout,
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
