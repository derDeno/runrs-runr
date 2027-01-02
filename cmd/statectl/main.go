package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"

	"github.com/derDeno/runrs-runr/internal/buildinfo"
	"github.com/derDeno/runrs-runr/internal/state"
)

func main() {
	data := flag.String("data", "data", "controller state directory")
	version := flag.Bool("version", false, "print build version and exit")
	flag.Parse()
	if *version {
		fmt.Println("statectl", buildinfo.Current())
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, *data, flag.Args()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, data string, args []string) error {
	if len(args) == 1 && args[0] == "migrate-secrets" {
		return state.Migrate(ctx, data)
	}
	if len(args) == 2 {
		switch args[0] {
		case "keygen":
			return state.Keygen(data, args[1])
		case "rotate-secrets":
			return state.Rotate(data, args[1])
		case "restore-legacy":
			return state.RestoreLegacy(ctx, data, args[1])
		case "verify":
			return state.Verify(ctx, data, args[1])
		case "backup":
			return state.Backup(ctx, data, args[1])
		case "restore":
			return state.Restore(ctx, data, args[1])
		}
	}
	return errors.New("usage: statectl [-data PATH] keygen KEY | migrate-secrets | rotate-secrets NEW_KEY | backup ARCHIVE | verify ARCHIVE | restore ARCHIVE | restore-legacy OLD_ARCHIVE")
}
