package wtree

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
)

func runCommand(d Dependencies, args ...string) (int, string, string) {
	var out, stderr bytes.Buffer
	code := Run(context.Background(), args, &out, &stderr, d)
	return code, out.String(), stderr.String()
}

func TestCommandContractRejectsRetiredNamesAndInvalidArguments(t *testing.T) {
	for _, args := range [][]string{
		{"up", "--port", "3000"}, {"down"}, {"proxy", "ensure"},
		{"machine", "start"}, {"routes"}, {"add"}, {"add", "0"},
		{"add", "65536"}, {"add", "3000", "one", "extra"},
		{"add", "3000", ""}, {"remove", ""}, {"remove", "one", "extra"}, {"start", "extra"},
		{"stop", "extra"}, {"status", "extra"},
	} {
		if code, _, _ := runCommand(Dependencies{}, args...); code == 0 {
			t.Errorf("unexpected success: %q", args)
		}
	}
}

func TestCommandContractStatusIsReadOnlyAndPerRoute(t *testing.T) {
	d, _, registry := fixture(t)
	d.Platform = "linux"
	for _, r := range []Route{{Slug: "first", Port: 3001, Worktree: "/one"}, {Slug: "second", Port: 3002, Worktree: "/two"}} {
		if err := registry.Register(r); err != nil {
			t.Fatal(err)
		}
	}
	ensured := false
	d.Relay = &RelayManager{
		Probe:  func(context.Context) error { return nil },
		Ensure: func(context.Context) error { ensured = true; return nil },
	}
	d.OriginProbe = func(_ context.Context, address string) error {
		if strings.HasSuffix(address, ":3002") {
			return errors.New("unreachable")
		}
		return nil
	}
	code, out, errOut := runCommand(d, "status")
	if code != 1 || errOut != "" || !strings.HasPrefix(out, "Proxy: serving\n") || !strings.Contains(out, "first.wtree.dev\t127.0.0.1:3001\t/one\tserving") || !strings.Contains(out, "second.wtree.dev\t127.0.0.1:3002\t/two\tstale (upstream down)") || ensured {
		t.Fatalf("status=%d stdout=%q stderr=%q ensured=%v", code, out, errOut, ensured)
	}
}

func TestCommandContractEmptyStatusProbesProxy(t *testing.T) {
	d, _, _ := fixture(t)
	probed, ensured := false, false
	d.Relay = &RelayManager{
		Probe:  func(context.Context) error { probed = true; return errors.New("down") },
		Ensure: func(context.Context) error { ensured = true; return nil },
	}
	code, out, _ := runCommand(d, "status")
	if code != 0 || !probed || ensured || out != "Proxy: down\nNo routes\n" {
		t.Fatalf("status=%d stdout=%q probed=%v ensured=%v", code, out, probed, ensured)
	}
}

func TestCommandContractPositionalAddAndRemove(t *testing.T) {
	d, _, registry := fixture(t)
	d.Platform = "linux"
	started, stopped := false, false
	d.Relay = &RelayManager{
		Ensure: func(context.Context) error { started = true; return nil },
		Probe:  func(context.Context) error { return nil },
		Stop:   func(context.Context) error { stopped = true; return nil },
	}
	if code, out, errOut := runCommand(d, "add", "3000", "my-route"); code != 0 || !started || !strings.Contains(out, "my-route.wtree.dev") {
		t.Fatalf("add=%d stdout=%q stderr=%q started=%v", code, out, errOut, started)
	}
	if code, _, errOut := runCommand(d, "remove", ""); code == 0 || !strings.Contains(errOut, "slug cannot be empty") {
		t.Fatalf("remove empty slug=%d stderr=%q", code, errOut)
	}
	if routes, err := registry.List(context.Background()); err != nil || len(routes) != 1 {
		t.Fatalf("empty slug changed routes=%v err=%v", routes, err)
	}
	if code, _, errOut := runCommand(d, "remove", "my-route"); code != 0 || stopped {
		t.Fatalf("remove=%d stderr=%q stopped=%v", code, errOut, stopped)
	}
	if routes, err := registry.List(context.Background()); err != nil || len(routes) != 0 {
		t.Fatalf("routes=%v err=%v", routes, err)
	}
}
