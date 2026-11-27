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
