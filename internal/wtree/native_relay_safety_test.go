package wtree

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRelayReadyTransactionSerializesStop(t *testing.T) {
	_, _, manager, _ := nativeFixture(t)
	entered, release := make(chan struct{}), make(chan struct{})
	result := make(chan error, 1)
	go func() {
		result <- manager.WithReady(context.Background(), func() error { close(entered); <-release; return nil })
	}()
	<-entered
	stopped := make(chan error, 1)
	go func() { stopped <- manager.Stop(context.Background()) }()
	select {
	case err := <-stopped:
		t.Fatalf("stop ran during route transaction: %v", err)
	case <-time.After(150 * time.Millisecond):
	}
	close(release)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
}

func TestCanceledRelayLaunchCannotStartAfterStop(t *testing.T) {
	p, _, _, address := nativeFixture(t)
	if err := os.MkdirAll(filepath.Dir(p.Cert), 0700); err != nil {
		t.Fatal(err)
	}
	testCertificate(t, p, []string{"*.wtree.dev"}, time.Now().Add(-time.Hour), time.Now().Add(time.Hour), false)
	release := make(chan struct{})
	launched := make(chan struct{})
	result := make(chan error, 1)
	late := make(chan error, 1)
	manager := newNativeRelayManager(p, address, func(_ context.Context, ticket string) error {
		go func() {
			<-release
			late <- runRelayWithTicket(p.Registry, ticket, func(ready func()) error {
				listener, err := net.Listen("tcp4", address)
				if err == nil {
					listener.Close()
				}
				return err
			})
		}()
		close(launched)
		return nil
	}, io.Discard)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { result <- manager.Ensure(ctx) }()
	<-launched
	cancel()
	if err := <-result; err == nil {
		t.Fatal("canceled start succeeded")
	}
	if err := manager.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-late; err == nil || !strings.Contains(err.Error(), "revoked") {
		t.Fatalf("delayed helper was not rejected: %v", err)
	}
}

func TestFailedRelayLaunchRevokesTicket(t *testing.T) {
	for _, tc := range []struct {
		name      string
		launchErr error
		want      string
	}{
		{"launch error", errors.New("sudo launch failed"), "sudo launch failed"},
		{"readiness timeout", nil, "did not become ready"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, _, _, address := nativeFixture(t)
			helper := make(chan func() error, 1)
			manager := newNativeRelayManager(p, address, func(_ context.Context, ticket string) error {
				helper <- func() error {
					return runRelayWithTicket(p.Registry, ticket, func(func()) error {
						return errors.New("unexpected helper bind")
					})
				}
				return tc.launchErr
			}, io.Discard)
			if err := manager.Ensure(context.Background()); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("start error = %v, want %q", err, tc.want)
			}
			if err := manager.Stop(context.Background()); err != nil {
				t.Fatal(err)
			}
			if err := (<-helper)(); err == nil || !strings.Contains(err.Error(), "revoked") {
				t.Fatalf("delayed helper was not rejected: %v", err)
			}
		})
	}
}

func TestStopRevokesTicketAcrossProcesses(t *testing.T) {
	if os.Getenv("WTREE_TEST_DELAYED_HELPER") == "1" {
		_, _ = os.Stdout.Write([]byte("r"))
		var b [1]byte
		if _, err := io.ReadFull(os.Stdin, b[:]); err != nil {
			os.Exit(2)
		}
		err := runRelayWithTicket(os.Getenv("WTREE_TEST_REGISTRY"), os.Getenv("WTREE_TEST_TICKET"), func(func()) error {
			os.Exit(3)
			return nil
		})
		if err == nil || !strings.Contains(err.Error(), "revoked") {
			os.Exit(4)
		}
		os.Exit(0)
	}
	p, _, manager, _ := nativeFixture(t)
	ticket, err := newRelayTicket(context.Background(), p.Registry)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestStopRevokesTicketAcrossProcesses$")
	cmd.Env = append(os.Environ(), "WTREE_TEST_DELAYED_HELPER=1", "WTREE_TEST_REGISTRY="+p.Registry, "WTREE_TEST_TICKET="+ticket)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	var b [1]byte
	if _, err := io.ReadFull(stdout, b[:]); err != nil {
		t.Fatal(err)
	}
	if err := manager.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := stdin.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("delayed helper: %v", err)
	}
}

func TestStopFailsClosedWhenStartupLockIsHeld(t *testing.T) {
	p, _, manager, _ := nativeFixture(t)
	unlock, err := acquireRelayStartupLock(context.Background(), p.Registry)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := manager.Stop(ctx); err == nil || !strings.Contains(err.Error(), "startup") {
		t.Fatalf("stop should report unresolved startup: %v", err)
	}
	unlock()
	if err := manager.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestCanceledRelayLaunchWaitsForClaimedHelper(t *testing.T) {
	p, _, _, address := nativeFixture(t)
	if err := os.MkdirAll(filepath.Dir(p.Cert), 0700); err != nil {
		t.Fatal(err)
	}
	testCertificate(t, p, []string{"*.wtree.dev"}, time.Now().Add(-time.Hour), time.Now().Add(time.Hour), false)
	claimed, release := make(chan struct{}), make(chan struct{})
	helperDone := make(chan error, 1)
	manager := newNativeRelayManager(p, address, func(_ context.Context, ticket string) error {
		go func() {
			helperDone <- runRelayWithTicket(p.Registry, ticket, func(ready func()) error {
				close(claimed)
				<-release
				listener, err := net.Listen("tcp4", address)
				if err != nil {
					return err
				}
				defer listener.Close()
				return serveNativeRelayReady(listener, p.Cert, p.Key, p.Registry, ready)
			})
		}()
		return nil
	}, io.Discard)
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() { result <- manager.Ensure(ctx) }()
	<-claimed
	cancel()
	select {
	case err := <-result:
		t.Fatalf("start returned before claimed helper settled: %v", err)
	case <-time.After(150 * time.Millisecond):
	}
	close(release)
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("start error = %v, want cancellation", err)
	}
	if err := <-helperDone; err != nil {
		t.Fatalf("helper: %v", err)
	}
	if err := manager.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp4", address)
	if err != nil {
		t.Fatalf("helper left listener open: %v", err)
	}
	listener.Close()
}

func TestRelayStopDoesNotHideMissingControlWithOccupiedPort(t *testing.T) {
	_, _, manager, address := nativeFixture(t)
	if err := manager.Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	// Use a different nonexistent control path while the listener remains live.
	dir, err := os.MkdirTemp(os.Getenv("TMPDIR"), "wtree-orphan-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	p := Paths{Dir: dir, Registry: filepath.Join(dir, "routes.json")}
	other := newNativeRelayManager(p, address, func(context.Context, string) error { return nil }, io.Discard)
	if err := other.Stop(context.Background()); err == nil || !strings.Contains(err.Error(), "still occupied") {
		t.Fatalf("stop: %v", err)
	}
}

func TestRelayProbeTimesOutStalledTLS(t *testing.T) {
	p, _, _, _ := nativeFixture(t)
	if _, err := ProvisionTLS(p, io.Discard); err != nil {
		t.Fatal(err)
	}
	tcp, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer tcp.Close()
	accepted := make(chan net.Conn, 1)
	go func() {
		c, err := tcp.Accept()
		if err == nil {
			accepted <- c
		}
	}()
	unix, err := net.Listen("unix", relaySocketPath(p.Registry))
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close()
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(relayInfo{Registry: p.Registry, Cert: p.Cert, Key: p.Key, Address: tcp.Addr().String()})
	})}
	go server.Serve(unix)
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	err = probeNativeRelay(ctx, p, tcp.Addr().String())
	if err == nil || time.Since(start) > time.Second {
		t.Fatalf("stalled probe err=%v duration=%s", err, time.Since(start))
	}
	select {
	case c := <-accepted:
		c.Close()
	default:
	}
}

func TestRelayHelperRejectsRootAndLongSocketPath(t *testing.T) {
	called := false
	hooks := RelayHelperHooks{Bind: func(string) (RelaySocket, error) { called = true; return &fakeRelaySocket{}, nil }, Drop: func(int, int) error { return nil }, Serve: func(RelaySocket) error { return nil }}
	if err := RunRelayHelper(0, 1, hooks); err == nil || called {
		t.Fatalf("root uid accepted: %v bind=%t", err, called)
	}
	if err := RunRelayHelper(1, 0, hooks); err == nil || called {
		t.Fatalf("root gid accepted: %v bind=%t", err, called)
	}
	long := filepath.Join(t.TempDir(), strings.Repeat("a", 120))
	if err := privateRelayDir(long); err == nil || !strings.Contains(err.Error(), "shorter") {
		t.Fatalf("long socket path: %v", err)
	}
}
