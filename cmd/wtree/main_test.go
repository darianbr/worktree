package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"github.com/darianbr/worktree/internal/wtree"
)

func TestDependencyFreeCommands(t *testing.T) {
	for _, args := range [][]string{{"version"}, {"--help"}, {"help"}, {"relay-helper"}, {"migrate-config", "extra"}} {
		t.Run(args[0], func(t *testing.T) {
			var out, stderr bytes.Buffer
			called := false
			load := func() (wtree.Dependencies, error) {
				called = true
				return wtree.Dependencies{}, errors.New("must not initialize")
			}
			_ = runMain(context.Background(), args, &out, &stderr, load)
			if called {
				t.Fatal("initialized dependencies")
			}
			if args[0] == "relay-helper" && !bytes.Contains(stderr.Bytes(), []byte("requires uid")) {
				t.Fatalf("helper not dispatched: %s", stderr.String())
			}
		})
	}
}

func TestCommandSignalHandling(t *testing.T) {
	mode := os.Getenv("WTREE_TEST_SIGNAL_MODE")
	if mode != "" {
		ctx, cancel := commandContext([]string{mode})
		defer cancel()
		if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
			os.Exit(2)
		}
		select {
		case <-ctx.Done():
			if mode == "start" && errors.Is(ctx.Err(), context.Canceled) {
				os.Exit(0)
			}
			os.Exit(3)
		case <-time.After(time.Second):
			os.Exit(4)
		}
	}
	for _, mode := range []string{"relay-helper", "start"} {
		t.Run(mode, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestCommandSignalHandling$")
			cmd.Env = append(os.Environ(), "WTREE_TEST_SIGNAL_MODE="+mode)
			err := cmd.Run()
			if mode == "start" {
				if err != nil {
					t.Fatalf("regular CLI did not cancel: %v", err)
				}
				return
			}
			var exit *exec.ExitError
			if !errors.As(err, &exit) {
				t.Fatalf("helper was not terminated by SIGTERM: %v", err)
			}
			status, ok := exit.Sys().(syscall.WaitStatus)
			if !ok || !status.Signaled() || status.Signal() != syscall.SIGTERM {
				t.Fatalf("helper exit status = %v, want SIGTERM", exit.Sys())
			}
		})
	}
}
