package wtree

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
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
	if askpass != "" {
		env = append(env, "SUDO_ASKPASS="+askpass)
	}
	args := []string{"sudo", "-A", "-v"}
	if err := runner.Run(ctx, args, stdin, stdout, stderr, env); err != nil {
		return fmt.Errorf("authorize sudo: %w", err)
	}
	return nil
}
