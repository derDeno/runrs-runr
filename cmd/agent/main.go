package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"github.com/derDeno/runrs-runr/internal/buildinfo"
	"github.com/derDeno/runrs-runr/internal/host"
	"github.com/derDeno/runrs-runr/internal/simulation"
)

func main() {
	url := flag.String("controller", "http://127.0.0.1:8080", "simulation controller URL")
	data := flag.String("data", "agent-data", "persistent agent state directory")
	hostConfig := flag.String("host-config", "", "native Linux or macOS host agent settings file")
	selfUpdate := flag.Bool("self-update", false, "allow the controller to install agent releases in the private state directory")
	nativeJob := flag.String("native-job", "", "internal native worker assignment")
	version := flag.Bool("version", false, "print build version and exit")
	checkCache := flag.Bool("check-playwright-cache", false, "check Playwright cache support and exit")
	checkLinux := flag.Bool("check-universal-linux", false, "check universal Linux profile support and exit")
	flag.Parse()
	if *checkLinux || *checkCache {
		if runtime.GOOS != "linux" {
			os.Exit(1)
		}
		return
	}
	if *version {
		fmt.Println("runrs-runr-agent", buildinfo.Current())
		return
	}
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if *nativeJob != "" {
		if err := host.RunNativeWorker(*data, *nativeJob); err != nil {
			logger.Error("native worker failed", "error", err)
			os.Exit(1)
		}
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *hostConfig != "" {
		if err := host.RunAgent(ctx, *hostConfig, *data, *selfUpdate); err != nil && ctx.Err() == nil {
			logger.Error("host agent failed", "error", err)
			os.Exit(1)
		}
		return
	}

	if err := os.MkdirAll(*data, 0700); err != nil {
		logger.Error("create agent state directory", "error", err)
		os.Exit(1)
	}
	agent := simulation.Agent{
		ControllerURL: *url,
		Client:        &http.Client{Timeout: 10 * time.Second},
		Runner:        simulation.SimulatedRunner{Dir: *data},
	}
	for {
		handled, err := agent.Step(ctx)
		if err != nil {
			logger.Error("simulation step failed", "error", err)
			os.Exit(1)
		}
		if !handled {
			logger.Info("simulation queue drained")
			return
		}
	}
}
