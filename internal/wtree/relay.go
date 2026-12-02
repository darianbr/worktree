package wtree

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"time"
)

// SudoAuthorizationRunner executes the attached sudo authorization command.
// It exists separately from relay launch so credentials can be established
// before any detached helper process is started.
type SudoAuthorizationRunner interface {
	Run(context.Context, []string, io.Reader, io.Writer, io.Writer, []string) error
}

type execSudoAuthorizationRunner struct{}

func (execSudoAuthorizationRunner) Run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer, env []string) error {
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.Env = env
	return cmd.Run()
}

// AuthorizeSudo validates sudo credentials while keeping the process attached
// to the user's terminal. A detached launch must never precede this call.
func AuthorizeSudo(ctx context.Context, hasTTY bool, askpass string, stdin io.Reader, stdout, stderr io.Writer, runner SudoAuthorizationRunner) error {
	if !hasTTY && askpass == "" {
		return errors.New("sudo authorization requires an interactive terminal or SUDO_ASKPASS")
	}
	if runner == nil {
		return errors.New("sudo authorization runner is not configured")
	}
	env := os.Environ()
	args := []string{"sudo"}
	if !hasTTY {
		args = append(args, "-A")
		env = append(env, "SUDO_ASKPASS="+askpass)
	}
	args = append(args, "-v")
	if err := runner.Run(ctx, args, stdin, stdout, stderr, env); err != nil {
		return fmt.Errorf("authorize sudo: %w", err)
	}
	return nil
}

// RelayLaunchError identifies failures from starting the privileged relay helper.
// It is intentionally distinct from readiness timeouts so callers report the
// actual sudo or helper launch failure first.
type RelayLaunchError struct {
	Err error
}

func (e *RelayLaunchError) Error() string { return fmt.Sprintf("launch relay: %v", e.Err) }
func (e *RelayLaunchError) Unwrap() error { return e.Err }

// RelayLaunchRunner starts the detached privileged relay helper.
type RelayLaunchRunner interface {
	Launch(context.Context, []string, []string) error
}

type execRelayLaunchRunner struct{}

func (execRelayLaunchRunner) Launch(ctx context.Context, args []string, env []string) error {
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Env = env
	cmd.Stdin = nil
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// EnsureRelay authorizes first, then launches the helper. No launch is attempted
// until sudo authorization has succeeded.
func EnsureRelay(authorize func() error, launch func() error) error {
	if authorize == nil || launch == nil {
		return errors.New("relay authorization and launch functions are required")
	}
	if err := authorize(); err != nil {
		return fmt.Errorf("authorize relay: %w", err)
	}
	if err := launch(); err != nil {
		return err
	}
	return nil
}

// LaunchRelay starts the helper with non-interactive sudo only after authorization.
// Helper configuration is passed as arguments and launch details are preserved.
func LaunchRelay(ctx context.Context, helperPath string, config []string, runner RelayLaunchRunner) error {
	if runner == nil {
		return &RelayLaunchError{Err: errors.New("relay launch runner is not configured")}
	}
	args := []string{"sudo", "-n", "-b", helperPath}
	args = append(args, config...)
	if err := runner.Launch(ctx, args, os.Environ()); err != nil {
		return &RelayLaunchError{Err: err}
	}
	return nil
}

// RelayManager owns the lifecycle of the local HTTPS relay.
type RelayManager struct {
	Ensure    func(context.Context) error
	Probe     func(context.Context) error
	Stop      func(context.Context) error
	WithReady func(context.Context, func() error) error
}

// ProbeRelay verifies the local HTTPS relay without creating a route.
func ProbeRelay(ctx context.Context) error {
	return probeRelayAt(ctx, "127.0.0.1:443", "probe.wtree.dev", nil)
}

func probeRelayAt(ctx context.Context, address, serverName string, roots *x509.CertPool) error {
	probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	dialer := tls.Dialer{
		NetDialer: &net.Dialer{},
		Config: &tls.Config{
			RootCAs:    roots,
			ServerName: serverName,
			MinVersion: tls.VersionTLS12,
		},
	}
	conn, err := dialer.DialContext(probeCtx, "tcp", address)
	if err != nil {
		return fmt.Errorf("probe HTTPS relay at %s: %w", address, err)
	}
	if err := conn.Close(); err != nil {
		return fmt.Errorf("close HTTPS relay probe connection: %w", err)
	}
	return nil
}
