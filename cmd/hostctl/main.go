package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/derDeno/runrs-runr/internal/buildinfo"
	"github.com/derDeno/runrs-runr/internal/host"
	"github.com/derDeno/runrs-runr/internal/state"
)

func main() {
	data := flag.String("data", "data", "controller state directory")
	version := flag.Bool("version", false, "print build version and exit")
	flag.Parse()
	if *version {
		fmt.Println("hostctl", buildinfo.Current())
		return
	}
	if err := run(*data, flag.Args()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(data string, args []string) error {
	usage := errors.New("usage: hostctl [-data PATH] list | invite HOST | approve HOST FINGERPRINT | revoke HOST")
	if len(args) == 0 {
		return usage
	}
	ctx := context.Background()
	lock, err := state.LockOperator(data)
	if err != nil {
		return err
	}
	defer lock.Close()
	registry, err := host.OpenRegistry(ctx, filepath.Join(data, "hosts.db"))
	if err != nil {
		return err
	}
	defer registry.Close()
	switch {
	case args[0] == "list" && len(args) == 1:
		records, err := registry.List(ctx)
		if err != nil {
			return err
		}
		encoder := json.NewEncoder(os.Stdout)
		encoder.SetIndent("", "  ")
		return encoder.Encode(records)
	case args[0] == "invite" && len(args) == 2:
		code, err := registry.Invite(ctx, args[1])
		if err != nil {
			return err
		}
		fmt.Println(code)
		return nil
	case args[0] == "approve" && len(args) == 3:
		return registry.Approve(ctx, args[1], args[2])
	case args[0] == "revoke" && len(args) == 2:
		return registry.Revoke(ctx, args[1])
	default:
		return usage
	}
}
