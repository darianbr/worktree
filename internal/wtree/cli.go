package wtree

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

const usage = "Usage: wtree up --port <1..65535> [--slug <slug>] | down [--slug <slug>] | status | machine start | machine stop | proxy ensure | version\n"

// Run executes one CLI invocation; status and help do not require a container engine.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer, deps Dependencies) int {
	deps.Stderr = stderr
	fail := func(err error) int { fmt.Fprintln(stderr, "wtree:", err); return 1 }
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 1
	}
	if args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprint(stdout, usage)
		return 0
	}
	if len(args) >= 2 && args[0] == "proxy" && args[1] == "relay-helper" {
		if err := deps.RelayHelper(ctx, args[2:]); err != nil {
			return fail(err)
		}
		return 0
	}
	if len(args) == 2 && args[0] == "proxy" && args[1] == "ensure" {
		if deps.Relay == nil || deps.Relay.Ensure == nil {
			return fail(errors.New("HTTPS relay is not configured"))
		}
		if err := deps.Relay.Ensure(ctx); err != nil {
			return fail(err)
		}
		fmt.Fprintln(stdout, "HTTPS relay ready")
		return 0
	}
	if len(args) == 2 && args[0] == "machine" {
		switch args[1] {
		case "start":
			if deps.Platform == "darwin" {
				if deps.Relay == nil || deps.Relay.Ensure == nil {
					return fail(errors.New("HTTPS relay is not configured"))
				}
				if err := deps.Relay.Ensure(ctx); err != nil {
					return fail(err)
				}
				fmt.Fprintln(stdout, "HTTPS relay ready")
				return 0
			}
			routes, err := deps.Registry.List(ctx)
			if err != nil {
				return fail(err)
			}
			if len(routes) == 0 {
				fmt.Fprintln(stdout, "No active routes")
				return 0
			}
			if _, err := Reconcile(ctx, deps); err != nil {
				return fail(err)
			}
			fmt.Fprintln(stdout, "Proxy machine started")
			return 0
		case "stop":
			if deps.Platform == "darwin" {
				return fail(errors.New("macOS relay stop is not supported; remove routes to stop access"))
			}
			if deps.Engine == nil {
				return fail(errors.New("container engine is not configured"))
			}
			engine, err := deps.Engine(ctx)
			if err != nil {
				return fail(err)
			}
			state, err := engine.State(ctx)
			if err != nil {
				return fail(err)
			}
			if state == ContainerRunning {
				if err := engine.Stop(ctx); err != nil {
					return fail(fmt.Errorf("stop Caddy: %w", err))
				}
			}
			fmt.Fprintln(stdout, "Proxy machine stopped")
			return 0
		default:
			return fail(errors.New("usage: machine start|stop"))
		}
	}
	if args[0] == "proxy" {
		fmt.Fprint(stderr, usage)
		return fail(errors.New("usage: proxy ensure"))
	}
	if args[0] != "up" && args[0] != "down" && args[0] != "status" && args[0] != "machine" {
		fmt.Fprint(stderr, usage)
		return fail(fmt.Errorf("unknown command %q", args[0]))
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.SetOutput(stderr)
	slug := flags.String("slug", "", "route slug")
	port := flags.String("port", "", "upstream port")
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}
	if flags.NArg() != 0 {
		return fail(errors.New("unexpected positional arguments"))
	}
	if args[0] == "status" && (*slug != "" || *port != "") {
		return fail(errors.New("status takes no options"))
	}
	if args[0] == "down" && *port != "" {
		return fail(errors.New("down does not accept --port"))
	}
	var p uint64
	if args[0] == "up" {
		var err error
		p, err = strconv.ParseUint(*port, 10, 16)
		if err != nil || p == 0 {
			return fail(errors.New("--port must be a number from 1 to 65535"))
		}
	}
	if deps.Registry == nil {
		return fail(errors.New("route registry is not configured"))
	}
	if args[0] == "status" {
		routes, err := deps.Registry.List(ctx)
		if err != nil {
			return fail(err)
		}
		if len(routes) == 0 {
			// Nothing to serve; a read-only status must not require the engine.
			return 0
		}
		state, reconcileErr := Reconcile(ctx, deps)
		for _, r := range routes {
			fmt.Fprintf(stdout, "https://%s.wtree.dev\t127.0.0.1:%d\t%s\t%s\n", r.Slug, r.Port, r.Worktree, stateLabel(state))
		}
		if state != ProxyServing {
			hint := "inspect: podman logs wtree-caddy"
			if reconcileErr != nil {
				hint = StaleHint(reconcileErr)
			}
			fmt.Fprintf(stdout, "hint: %s\n", hint)
			return 1
		}
		return 0
	}
	var root, branch string
	if args[0] == "up" || *slug == "" {
		if deps.Git == nil {
			return fail(errors.New("Git is not configured"))
		}
		var err error
		root, branch, err = deps.Git.Worktree(ctx)
		if err != nil {
			return fail(err)
		}
	}
	if args[0] == "up" {
		// Threshold management is a production concern; it is skipped when no
		// SudoRunner is injected so unit tests never touch the real sysctl or sudo.
		if runtime.GOOS == "linux" && deps.Sudo != nil {
			if err := EnsureThreshold443(deps.Paths, CurrentThreshold, deps.Sudo); err != nil {
				return fail(err)
			}
		}
		if _, err := Reconcile(ctx, deps); err != nil {
			return fail(err)
		}
		resolved, err := ResolveSlug(*slug, branch)
		if err != nil {
			return fail(err)
		}
		if err = addRoute(ctx, deps, Route{Slug: resolved, Port: uint16(p), Worktree: root}); err != nil {
			return fail(err)
		}
		fmt.Fprintf(stdout, "https://%s.wtree.dev\n", resolved)
		return 0
	}
	if deps.Platform != "darwin" {
		if _, err := Reconcile(ctx, deps); err != nil {
			return fail(err)
		}
	}
	if *slug != "" {
		var err error
		*slug, err = ResolveSlug(*slug, "")
		if err != nil {
			return fail(err)
		}
	}
	removed, err := removeRoute(ctx, deps, *slug, root)
	if err != nil {
		return fail(err)
	}
	if removed && runtime.GOOS == "linux" && deps.Sudo != nil {
		remaining, listErr := deps.Registry.List(ctx)
		if listErr == nil && len(remaining) == 0 {
			// Best-effort (spec D5): the route is already gone, so `down` reports
			// success even if restore fails. RestoreThreshold prints the one-line
			// manual command and keeps the marker so a later command retries.
			_ = RestoreThreshold(deps.Paths, CurrentThreshold, deps.Sudo)
		}
	}
	if removed {
		fmt.Fprintln(stdout, "Route removed")
	} else {
		fmt.Fprintln(stdout, "No matching route")
	}
	return 0
}

type ExecGit struct{}

func (ExecGit) Worktree(ctx context.Context) (string, string, error) {
	out, err := exec.CommandContext(ctx, "git", "rev-parse", "--show-toplevel").CombinedOutput()
	if err != nil {
		return "", "", fmt.Errorf("find Git worktree: %w: %s", err, strings.TrimSpace(string(out)))
	}
	root, err := filepath.Abs(strings.TrimSpace(string(out)))
	if err != nil {
		return "", "", err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return "", "", fmt.Errorf("resolve Git worktree: %w", err)
	}
	out, err = exec.CommandContext(ctx, "git", "symbolic-ref", "--quiet", "--short", "HEAD").Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 {
			return root, "", nil
		}
		return "", "", fmt.Errorf("find Git branch: %w", err)
	}
	return root, strings.TrimSpace(string(out)), nil
}

func DefaultDependencies() (Dependencies, error) {
	p, err := ConfigPaths()
	if err != nil {
		return Dependencies{}, err
	}
	for _, v := range []*string{&p.Dir, &p.Cert, &p.Key, &p.Registry, &p.Config} {
		*v, err = filepath.Abs(*v)
		if err != nil {
			return Dependencies{}, err
		}
	}
	r, err := OpenRegistry(p.Registry)
	if err != nil {
		return Dependencies{}, err
	}
	relayExecutable, err := os.Executable()
	if err != nil {
		return Dependencies{}, err
	}
	relayHelper := relayExecutable
	relay := &RelayManager{Ensure: func(ctx context.Context) error {
		stdin := io.Reader(os.Stdin)
		stdout := io.Writer(os.Stdout)
		stderr := io.Writer(os.Stderr)
		stdinInfo, _ := os.Stdin.Stat()
		hasTTY := stdinInfo != nil && stdinInfo.Mode()&os.ModeCharDevice != 0
		return EnsureRelay(func() error {
			return AuthorizeSudo(ctx, hasTTY, os.Getenv("SUDO_ASKPASS"), stdin, stdout, stderr, execSudoAuthorizationRunner{})
		}, func() error {
			config := []string{
				"proxy", "relay-helper",
				"--uid=" + strconv.Itoa(os.Getuid()),
				"--gid=" + strconv.Itoa(os.Getgid()),
				"--cert=" + p.Cert,
				"--key=" + p.Key,
				"--registry=" + p.Registry,
			}
			return LaunchRelay(ctx, relayHelper, config, execRelayLaunchRunner{})
		})
	}}
	relay.Probe = ProbeRelay
	return Dependencies{Paths: p, Registry: r, Git: ExecGit{}, Sudo: prodSudo, Relay: relay, Platform: runtime.GOOS, Engine: func(ctx context.Context) (LifecycleEngine, error) {
		e, err := SelectEngine(ctx)
		if err != nil {
			return nil, err
		}
		return &e, nil
	}}, nil
}

func (deps Dependencies) RelayHelper(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("relay-helper", flag.ContinueOnError)
	flags.SetOutput(deps.Stderr)
	uidText := flags.String("uid", "", "invoking user UID")
	gidText := flags.String("gid", "", "invoking user GID")
	cert := flags.String("cert", "", "TLS certificate")
	key := flags.String("key", "", "TLS private key")
	registry := flags.String("registry", "", "route registry")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("relay helper takes no positional arguments")
	}
	uid, uidErr := strconv.Atoi(*uidText)
	gid, gidErr := strconv.Atoi(*gidText)
	if uidErr != nil || gidErr != nil || *cert == "" || *key == "" || *registry == "" {
		return errors.New("relay helper requires uid, gid, cert, key, and registry")
	}
	return RunRelayServer(uid, gid, *cert, *key, *registry)
}
