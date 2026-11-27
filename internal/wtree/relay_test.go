package wtree

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
)

type recordingSudoRunner struct {
	args   []string
	env    []string
	stdin  interface{}
	stdout interface{}
	stderr interface{}
	err    error
}

func (r *recordingSudoRunner) Run(_ context.Context, args []string, stdin io.Reader, stdout io.Writer, stderr io.Writer, env []string) error {
	r.args = append([]string(nil), args...)
	r.env = append([]string(nil), env...)
	r.stdin = stdin
	r.stdout = stdout
	r.stderr = stderr
	return r.err
}

func TestSudoAuthorizationUsesAttachedTerminal(t *testing.T) {
	stdin := strings.NewReader("password\n")
	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	runner := &recordingSudoRunner{}

	err := AuthorizeSudo(context.Background(), true, "", stdin, stdout, stderr, runner)
	if err != nil {
		t.Fatalf("AuthorizeSudo: %v", err)
	}
	if got := strings.Join(runner.args, " "); got != "sudo -A -v" {
		t.Fatalf("sudo args = %q, want %q", got, "sudo -A -v")
	}
	if runner.stdin != stdin || runner.stdout != stdout || runner.stderr != stderr {
		t.Fatal("sudo authorization did not preserve terminal I/O")
	}
}

func TestSudoAuthorizationUsesAskpassWithoutTTY(t *testing.T) {
	runner := &recordingSudoRunner{}

	err := AuthorizeSudo(context.Background(), false, "/usr/bin/askpass", bytes.NewReader(nil), &bytes.Buffer{}, &bytes.Buffer{}, runner)
	if err != nil {
		t.Fatalf("AuthorizeSudo: %v", err)
	}
	if got := strings.Join(runner.args, " "); got != "sudo -A -v" {
		t.Fatalf("sudo args = %q, want %q", got, "sudo -A -v")
	}
	found := false
	for _, value := range runner.env {
		if value == "SUDO_ASKPASS=/usr/bin/askpass" {
			found = true
		}
	}
	if !found {
		t.Fatalf("SUDO_ASKPASS missing from environment: %v", runner.env)
	}
}

func TestSudoAuthorizationRequiresAskpassWithoutTTY(t *testing.T) {
	runner := &recordingSudoRunner{err: errors.New("unexpected invocation")}

	err := AuthorizeSudo(context.Background(), false, "", bytes.NewReader(nil), &bytes.Buffer{}, &bytes.Buffer{}, runner)
	if err == nil || !strings.Contains(err.Error(), "SUDO_ASKPASS") {
		t.Fatalf("error = %v, want missing SUDO_ASKPASS guidance", err)
	}
	if runner.args != nil {
		t.Fatalf("sudo ran without askpass: %v", runner.args)
	}
}

type recordingRelayLauncher struct {
	args []string
	env  []string
	err  error
}

func (r *recordingRelayLauncher) Launch(_ context.Context, args []string, env []string) error {
	r.args = append([]string(nil), args...)
	r.env = append([]string(nil), env...)
	return r.err
}

func TestRelayAuthorizationPrecedesLaunch(t *testing.T) {
	var calls []string
	authorize := func() error {
		calls = append(calls, "authorize")
		return nil
	}
	launch := func() error {
		calls = append(calls, "launch")
		return nil
	}

	if err := EnsureRelay(authorize, launch); err != nil {
		t.Fatalf("EnsureRelay: %v", err)
	}
	if got := strings.Join(calls, " "); got != "authorize launch" {
		t.Fatalf("call order = %q, want authorize launch", got)
	}
}

func TestRelayLaunchFailureIsNotReadinessTimeout(t *testing.T) {
	launcher := &recordingRelayLauncher{err: errors.New("sudo: a password is required")}

	err := LaunchRelay(context.Background(), "/usr/local/bin/wtree-relay", nil, launcher)
	var launchErr *RelayLaunchError
	if !errors.As(err, &launchErr) {
		t.Fatalf("error = %T %v, want *RelayLaunchError", err, err)
	}
	if !strings.Contains(err.Error(), "sudo: a password is required") {
		t.Fatalf("error = %v, want launch detail", err)
	}
	if got := strings.Join(launcher.args, " "); got != "sudo -n -b /usr/local/bin/wtree-relay" {
		t.Fatalf("launch args = %q", got)
	}
}

func TestRelayAuthorizationFailureSkipsLaunch(t *testing.T) {
	launched := false
	err := EnsureRelay(func() error { return errors.New("password rejected") }, func() error {
		launched = true
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "password rejected") {
		t.Fatalf("error = %v, want authorization failure", err)
	}
	if launched {
		t.Fatal("relay launched after authorization failure")
	}
}

type fakeRelaySocket struct{ closed bool }

func (s *fakeRelaySocket) Close() error { s.closed = true; return nil }

func TestRelayHelperBindsBeforePrivilegeDrop(t *testing.T) {
	var calls []string
	socket := &fakeRelaySocket{}
	hooks := RelayHelperHooks{
		Bind: func(address string) (RelaySocket, error) {
			calls = append(calls, "bind:"+address)
			return socket, nil
		},
		Drop: func(uid, gid int) error {
			calls = append(calls, "drop")
			return nil
		},
		Serve: func(got RelaySocket) error {
			if got != socket {
				t.Fatal("serve received different socket")
			}
			calls = append(calls, "serve")
			return nil
		},
	}

	if err := RunRelayHelper(1234, 5678, hooks); err != nil {
		t.Fatalf("RunRelayHelper: %v", err)
	}
	if got := strings.Join(calls, " "); got != "bind:127.0.0.1:443 drop serve" {
		t.Fatalf("call order = %q", got)
	}
}

func TestRelayHelperDoesNotServeAfterDropFailure(t *testing.T) {
	socket := &fakeRelaySocket{}
	served := false
	hooks := RelayHelperHooks{
		Bind:  func(string) (RelaySocket, error) { return socket, nil },
		Drop:  func(int, int) error { return errors.New("setgid denied") },
		Serve: func(RelaySocket) error { served = true; return nil },
	}

	err := RunRelayHelper(1234, 5678, hooks)
	if err == nil || !strings.Contains(err.Error(), "drop relay privileges") {
		t.Fatalf("error = %v, want privilege-drop failure", err)
	}
	if served {
		t.Fatal("relay served after privilege drop failure")
	}
	if !socket.closed {
		t.Fatal("relay socket remained open after privilege drop failure")
	}
}

func TestRelayLaunchUsesSudoBackgroundMode(t *testing.T) {
	launcher := &recordingRelayLauncher{}
	if err := LaunchRelay(context.Background(), "/usr/local/bin/wtree", []string{"proxy", "relay-helper"}, launcher); err != nil {
		t.Fatalf("LaunchRelay: %v", err)
	}
	if got := strings.Join(launcher.args, " "); got != "sudo -n -b /usr/local/bin/wtree proxy relay-helper" {
		t.Fatalf("launch args = %q", got)
	}
}
