package wtree

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const usage = "Usage: wtree add <port> [slug] | remove [slug] | start | stop | status | migrate-config | version\n" +
	"Before migrate-config, stop all old wtree binaries and helpers; v0.2 helpers are unguarded. Keep old binaries stopped after migration.\n"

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
	if args[0] == "relay-helper" {
		if err := deps.RelayHelper(ctx, args[1:]); err != nil {
			return fail(err)
		}
		return 0
	}
	if args[0] == "migrate-config" {
		if len(args) != 1 {
			return fail(errors.New("migrate-config takes no arguments"))
		}
		if err := MigrateConfig(ctx); err != nil {
			return fail(err)
		}
		fmt.Fprintln(stdout, "Configuration migrated; legacy files retained. Do not run old wtree binaries without reconciling changes.")
		return 0
	}
	if args[0] == "start" || args[0] == "stop" {
		if len(args) != 1 {
			return fail(fmt.Errorf("%s takes no arguments", args[0]))
		}
		if deps.Relay == nil {
			return fail(errors.New("HTTPS relay is not configured"))
		}
		if args[0] == "start" {
			if deps.Relay.Ensure == nil {
				return fail(errors.New("HTTPS relay start is not configured"))
			}
			if err := deps.Relay.Ensure(ctx); err != nil {
				return fail(err)
			}
			fmt.Fprintln(stdout, "HTTPS proxy ready")
		} else {
			if deps.Relay.Stop == nil {
				return fail(errors.New("HTTPS relay stop is not configured"))
			}
			if err := deps.Relay.Stop(ctx); err != nil {
				return fail(err)
			}
			fmt.Fprintln(stdout, "HTTPS proxy stopped")
		}
		return 0
	}
	if args[0] != "add" && args[0] != "remove" && args[0] != "status" {
		fmt.Fprint(stderr, usage)
		return fail(fmt.Errorf("unknown command %q", args[0]))
	}
	if args[0] == "status" && len(args) != 1 {
		return fail(errors.New("status takes no arguments"))
	}
	if args[0] == "add" && (len(args) < 2 || len(args) > 3) {
		return fail(errors.New("usage: add <port> [slug]"))
	}
	if args[0] == "remove" && len(args) > 2 {
		return fail(errors.New("usage: remove [slug]"))
	}
	slug := ""
	var p uint64
	if args[0] == "add" {
		var err error
		p, err = strconv.ParseUint(args[1], 10, 16)
		if err != nil || p == 0 {
			return fail(errors.New("port must be a number from 1 to 65535"))
		}
		if len(args) == 3 {
			slug = args[2]
			if slug == "" {
				return fail(errors.New("slug cannot be empty"))
			}
		}
	} else if args[0] == "remove" && len(args) == 2 {
		slug = args[1]
		if slug == "" {
			return fail(errors.New("slug cannot be empty"))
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
		var proxyErr error
		if deps.Relay == nil || deps.Relay.Probe == nil {
			proxyErr = errors.New("HTTPS proxy is not configured")
		} else {
			proxyErr = deps.Relay.Probe(ctx)
		}
		if proxyErr == nil {
			fmt.Fprintln(stdout, "Proxy: serving")
		} else {
			fmt.Fprintln(stdout, "Proxy: down")
		}
		if len(routes) == 0 {
			fmt.Fprintln(stdout, "No routes")
			return 0
		}
		failed := proxyErr != nil
		probe := deps.OriginProbe
		if probe == nil {
			probe = probeRouteOrigin
		}
		for _, r := range routes {
			address := net.JoinHostPort("127.0.0.1", strconv.Itoa(int(r.Port)))
			label := "serving"
			if proxyErr != nil {
				label = "stale (proxy down)"
			} else if err := probe(ctx, address); err != nil {
				label = "stale (upstream down)"
				failed = true
			}
			fmt.Fprintf(stdout, "https://%s.wtree.dev	%s	%s	%s\n", r.Slug, address, r.Worktree, label)
		}
		if failed {
			if proxyErr != nil {
				fmt.Fprintln(stdout, "hint: run: wtree start")
			} else {
				fmt.Fprintln(stdout, "hint: start the route server for each unavailable upstream")
			}
			return 1
		}
		return 0
	}
	var root, branch string
	if args[0] == "add" && slug != "" {
		if deps.Git != nil {
			if discoveredRoot, _, gitErr := deps.Git.Worktree(ctx); gitErr == nil {
				root = discoveredRoot
			}
		}
		if root == "" {
			var err error
			root, err = os.Getwd()
			if err != nil {
				return fail(fmt.Errorf("find current directory: %w", err))
			}
			root, err = filepath.Abs(root)
			if err != nil {
				return fail(fmt.Errorf("resolve current directory: %w", err))
			}
			root, err = filepath.EvalSymlinks(root)
			if err != nil {
				return fail(fmt.Errorf("resolve current directory: %w", err))
			}
		}
	} else if args[0] == "add" || slug == "" {
		if deps.Git == nil {
			return fail(errors.New("Git is not configured"))
		}
		var err error
		root, branch, err = deps.Git.Worktree(ctx)
		if err != nil {
			return fail(err)
		}
	}
	if args[0] == "add" {
		// Threshold management is a production concern; it is skipped when no
		// SudoRunner is injected so unit tests never touch the real sysctl or sudo.
		if deps.Platform == "" && runtime.GOOS == "linux" && deps.Sudo != nil {
			if err := EnsureThreshold443(deps.Paths, CurrentThreshold, deps.Sudo); err != nil {
				return fail(err)
			}
		}
		resolved, err := ResolveSlug(slug, branch)
		if err != nil {
			return fail(err)
		}
		route := Route{Slug: resolved, Port: uint16(p), Worktree: root}
		if deps.Relay != nil && deps.Relay.WithReady != nil && (deps.Platform == "linux" || deps.Platform == "darwin") {
			if err := deps.Relay.WithReady(ctx, func() error { return addRoute(ctx, deps, route) }); err != nil {
				return fail(err)
			}
			fmt.Fprintf(stdout, "https://%s.wtree.dev\n", resolved)
			return 0
		}
		if deps.Platform == "linux" || deps.Platform == "darwin" {
			if deps.Relay != nil && deps.Relay.Ensure != nil {
				if err := deps.Relay.Ensure(ctx); err != nil {
					return fail(err)
				}
			} else if _, err := Reconcile(ctx, deps); err != nil {
				return fail(err)
			}
		} else if _, err := Reconcile(ctx, deps); err != nil {
			return fail(err)
		}
		if err = addRoute(ctx, deps, route); err != nil {
			return fail(err)
		}
		fmt.Fprintf(stdout, "https://%s.wtree.dev\n", resolved)
		return 0
	}
	if deps.Platform != "darwin" && deps.Platform != "linux" {
		if _, err := Reconcile(ctx, deps); err != nil {
			return fail(err)
		}
	}
	if slug != "" {
		var err error
		slug, err = ResolveSlug(slug, "")
		if err != nil {
			return fail(err)
		}
	}
	removed, err := removeRoute(ctx, deps, slug, root)
	if err != nil {
		return fail(err)
	}
	if removed && deps.Platform == "" && runtime.GOOS == "linux" && deps.Sudo != nil {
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
	return defaultDependenciesWithContext(context.Background(), currentMigrationOptions())
}

func DefaultDependenciesContext(ctx context.Context) (Dependencies, error) {
	return defaultDependenciesWithContext(ctx, currentMigrationOptions())
}

func defaultDependencies(options migrationOptions) (Dependencies, error) {
	return defaultDependenciesWithRegistryOpenerContext(context.Background(), options, OpenRegistry)
}

func defaultDependenciesWithContext(ctx context.Context, options migrationOptions) (Dependencies, error) {
	return defaultDependenciesWithRegistryOpenerContext(ctx, options, OpenRegistry)
}

// The lock covers both preflight and registry creation, so no migration can
// publish between the check and OpenRegistry's directory creation.
func defaultDependenciesWithRegistryOpener(options migrationOptions, openRegistry func(string) (*Registry, error)) (Dependencies, error) {
	return defaultDependenciesWithRegistryOpenerContext(context.Background(), options, openRegistry)
}

func defaultDependenciesWithRegistryOpenerContext(ctx context.Context, options migrationOptions, openRegistry func(string) (*Registry, error)) (Dependencies, error) {
	lockCtx, cancel := context.WithTimeout(ctx, LockTimeout())
	defer cancel()
	release, err := acquireConfigMigrationLock(lockCtx, options)
	if err != nil {
		return Dependencies{}, err
	}
	defer release()
	if err := migrationPreflight(options); err != nil {
		return Dependencies{}, err
	}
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
	r, err := openRegistry(p.Registry)
	if err != nil {
		return Dependencies{}, err
	}
	relayExecutable, err := os.Executable()
	if err != nil {
		return Dependencies{}, err
	}
	relayHelper := relayExecutable
	launch := func(ctx context.Context, ticket string) error {
		stdin := io.Reader(os.Stdin)
		stdout := io.Writer(os.Stdout)
		stderr := io.Writer(os.Stderr)
		stdinInfo, _ := os.Stdin.Stat()
		hasTTY := stdinInfo != nil && stdinInfo.Mode()&os.ModeCharDevice != 0
		return EnsureRelay(func() error {
			return AuthorizeSudo(ctx, hasTTY, os.Getenv("SUDO_ASKPASS"), stdin, stdout, stderr, execSudoAuthorizationRunner{})
		}, func() error {
			config := []string{
				"relay-helper",
				"--uid=" + strconv.Itoa(os.Getuid()),
				"--gid=" + strconv.Itoa(os.Getgid()),
				"--cert=" + p.Cert,
				"--key=" + p.Key,
				"--registry=" + p.Registry,
				"--ticket=" + ticket,
			}
			return LaunchRelay(ctx, relayHelper, config, execRelayLaunchRunner{})
		})
	}
	relay := newNativeRelayManager(p, "127.0.0.1:443", launch, os.Stderr)
	return Dependencies{
		Paths: p, Registry: r, Git: ExecGit{}, Relay: relay,
		OriginProbe: probeRouteOrigin, Platform: runtime.GOOS,
	}, nil
}

func (deps Dependencies) RelayHelper(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("relay-helper", flag.ContinueOnError)
	flags.SetOutput(deps.Stderr)
	uidText := flags.String("uid", "", "invoking user UID")
	gidText := flags.String("gid", "", "invoking user GID")
	cert := flags.String("cert", "", "TLS certificate")
	key := flags.String("key", "", "TLS private key")
	registry := flags.String("registry", "", "route registry")
	ticket := flags.String("ticket", "", "one-use relay startup ticket")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("relay helper takes no positional arguments")
	}
	uid, uidErr := strconv.Atoi(*uidText)
	gid, gidErr := strconv.Atoi(*gidText)
	if uidErr != nil || gidErr != nil || *cert == "" || *key == "" || *registry == "" || *ticket == "" {
		return errors.New("relay helper requires uid, gid, cert, key, registry, and ticket")
	}
	return RunGuardedRelayServer(uid, gid, *cert, *key, *registry, *ticket)
}

func probeRouteOrigin(ctx context.Context, address string) error {
	dialer := net.Dialer{Timeout: 500 * time.Millisecond}
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return err
	}
	return conn.Close()
}
