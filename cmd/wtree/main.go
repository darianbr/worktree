package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/darianbr/worktree/internal/wtree"
)

var version = "dev"

func main() {
	ctx, stop := commandContext(os.Args[1:])
	defer stop()
	os.Exit(runMain(ctx, os.Args[1:], os.Stdout, os.Stderr, func() (wtree.Dependencies, error) {
		return wtree.DefaultDependenciesContext(ctx)
	}))
}

func runMain(ctx context.Context, args []string, stdout, stderr io.Writer, load func() (wtree.Dependencies, error)) int {
	if len(args) == 1 && args[0] == "version" {
		fmt.Fprintln(stdout, "wtree", version)
		return 0
	}
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" || args[0] == "relay-helper" || args[0] == "migrate-config" {
		return wtree.Run(ctx, args, stdout, stderr, wtree.Dependencies{})
	}
	deps, err := load()
	if err != nil {
		fmt.Fprintln(stderr, "wtree:", err)
		return 1
	}
	return wtree.Run(ctx, args, stdout, stderr, deps)
}

func commandContext(args []string) (context.Context, context.CancelFunc) {
	if len(args) > 0 && args[0] == "relay-helper" {
		// The long-running helper does not consume the CLI context. Leave
		// SIGTERM and SIGINT at their default terminating disposition.
		return context.WithCancel(context.Background())
	}
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}
