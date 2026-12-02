package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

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
