package wtree

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

type testGit struct {
	root, branch string
	err          error
}

func (g testGit) Worktree(context.Context) (string, string, error) { return g.root, g.branch, g.err }

type testEngine struct {
	paths     Paths
	state     ContainerState
	active    string
	fail      string
	stopError bool
	onReload  func()
	stopHook  func()
}

func (e *testEngine) State(context.Context) (ContainerState, error)            { return e.state, nil }
func (e *testEngine) CheckMounts(context.Context, Paths, ContainerState) error { return nil }
func (e *testEngine) Start(context.Context, Paths) error {
	if e.fail == "start" {
		return errors.New("startup failed")
	}
	if e.fail == "exited" {
		e.state = ContainerStopped
		return nil
	}
	e.state = ContainerRunning
	return e.load()
}
func (e *testEngine) StartExisting(context.Context) error {
	if e.fail == "start" {
		return errors.New("startup failed")
	}
	e.state = ContainerRunning
	return e.load()
}
func (e *testEngine) ValidateCandidate(context.Context, Paths, ContainerState) error {
	if e.fail == "validate" {
		return errors.New("validation failed")
	}
	return nil
}
func (e *testEngine) Reload(context.Context) error {
	if e.fail == "reload" {
		e.fail = ""
		return errors.New("reload failed")
	}
	if e.onReload != nil {
		f := e.onReload
		e.onReload = nil
		f()
	}
	return e.load()
}
func (e *testEngine) Stop(context.Context) error {
	if e.stopHook != nil {
		f := e.stopHook
		e.stopHook = nil
		f()
	}
	e.state = ContainerStopped
	return nil
}
func (e *testEngine) Remove(context.Context) error {
	if e.stopError {
		return errors.New("cannot remove container")
	}
	e.state = ContainerAbsent
	e.active = ""
	return nil
}
func (e *testEngine) load() error {
	b, err := os.ReadFile(e.paths.Config)
	e.active = string(b)
	return err
}

func testCertificate(t *testing.T, p Paths, names []string, before, after time.Time, mismatch bool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test"}, DNSNames: names, NotBefore: before, NotAfter: after, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	if mismatch {
		key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
	}
	k, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(p.Cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(p.Key, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: k}), 0600); err != nil {
		t.Fatal(err)
	}
}

func fixture(t *testing.T) (Dependencies, *testEngine, *Registry) {
	t.Helper()
	dir := t.TempDir()
	p := Paths{Dir: dir, Cert: filepath.Join(dir, "cert.pem"), Key: filepath.Join(dir, "key.pem"), Registry: filepath.Join(dir, "routes.json"), Config: filepath.Join(dir, "Caddyfile")}
	testCertificate(t, p, []string{"*.wtree.dev"}, time.Now().Add(-time.Hour), time.Now().Add(time.Hour), false)
	r, err := OpenRegistry(p.Registry)
	if err != nil {
		t.Fatal(err)
	}
	e := &testEngine{paths: p}
	return Dependencies{
		Paths: p, Registry: r, Git: testGit{root: "/work/tree", branch: "feat/JIRA-12345-feature"},
		Engine:      func(context.Context) (LifecycleEngine, error) { return e, nil },
		OriginProbe: func(context.Context, string) error { return nil },
		Relay: &RelayManager{Probe: func(context.Context) error {
			if e.state != ContainerRunning {
				return errors.New("proxy down")
			}
			return nil
		}},
	}, e, r
}
func invoke(d Dependencies, args ...string) (int, string, string) {
	var out, stderr bytes.Buffer
	code := Run(context.Background(), args, &out, &stderr, d)
	return code, out.String(), stderr.String()
}

func TestRunHelpAndInvalidInput(t *testing.T) {
	d, e, _ := fixture(t)
	for _, tc := range []struct {
		args []string
		code int
	}{{[]string{"--help"}, 0}, {[]string{"wat"}, 1}, {[]string{"add", "0"}, 1}, {[]string{"add", "65536"}, 1}, {[]string{"add", "abc"}, 1}, {[]string{"add"}, 1}, {[]string{"add", "80", "slug", "extra"}, 1}} {
		if code, _, _ := invoke(d, tc.args...); code != tc.code {
			t.Errorf("%v: got %d", tc.args, code)
		}
	}
	if e.state != ContainerAbsent {
		t.Fatal("invalid arguments started container")
	}
}

func TestRunRejectsLegacyCommands(t *testing.T) {
	d, e, _ := fixture(t)
	for _, args := range [][]string{{"up", "--port", "3000", "--slug", "old"}, {"down", "--slug", "old"}, {"machine", "start"}, {"machine", "stop"}, {"proxy", "ensure"}, {"proxy", "relay-helper"}, {"add", "--port", "3000"}, {"remove", "--slug", "old"}} {
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			var out, stderr bytes.Buffer
			if code := Run(context.Background(), args, &out, &stderr, d); code == 0 {
				t.Fatalf("legacy arguments accepted: %v", args)
			}
		})
	}
	if e.state != ContainerAbsent {
		t.Fatal("legacy command started container")
	}
}

func TestExplicitSlugAddDoesNotRequireGit(t *testing.T) {
	d, _, r := fixture(t)
	d.Git = testGit{err: errors.New("not a git repository")}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if code, out, errOut := invoke(d, "add", "3001", "darian"); code != 0 || !strings.Contains(out, "https://darian.wtree.dev") {
		t.Fatalf("add: %d %q %q", code, out, errOut)
	}
	routes, err := r.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(routes) != 1 || routes[0].Slug != "darian" || routes[0].Worktree != cwd {
		t.Fatalf("route: %#v", routes)
	}
}

func TestRunLifecycleAndDuplicate(t *testing.T) {
	d, e, r := fixture(t)
	if code, out, err := invoke(d, "add", "3000"); code != 0 || !strings.Contains(out, "https://jira-12345.wtree.dev") {
		t.Fatalf("up: %d %q %q", code, out, err)
	}
	old := e.active
	if code, _, err := invoke(d, "add", "4000"); code == 0 || !strings.Contains(err, "choose another slug") {
		t.Fatalf("duplicate: %d %q", code, err)
	}
	if e.active != old {
		t.Fatal("duplicate replaced active config")
	}
	if code, _, err := invoke(d, "add", "4000", "Zebra"); code != 0 {
		t.Fatalf("explicit: %s", err)
	}
	if code, out, err := invoke(d, "status"); code != 0 || strings.Index(out, "jira-12345") >= strings.Index(out, "zebra") {
		t.Fatalf("status %d %q %q", code, out, err)
	}
	if code, _, err := invoke(d, "remove"); code == 0 || !strings.Contains(err, "slug") {
		t.Fatalf("ambiguous down: %d %s", code, err)
	}
	if code, _, err := invoke(d, "remove", "zebra"); code != 0 {
		t.Fatalf("down: %s", err)
	}
	if code, _, err := invoke(d, "remove"); code != 0 {
		t.Fatalf("down current: %s", err)
	}
	if code, _, err := invoke(d, "remove"); code != 0 {
		t.Fatalf("repeat down: %s", err)
	}
	if routes, err := r.List(context.Background()); err != nil || len(routes) != 0 {
		t.Fatalf("routes: %v %v", routes, err)
	}
}

func TestRunDuplicateHasHintEvenIfCertificateDisappears(t *testing.T) {
	d, e, _ := fixture(t)
	if code, _, err := invoke(d, "add", "3000"); code != 0 {
		t.Fatal(err)
	}
	old := e.active
	if err := os.Remove(d.Paths.Cert); err != nil {
		t.Fatal(err)
	}
	if code, _, err := invoke(d, "add", "4000"); code == 0 || !strings.Contains(err, "choose another slug") {
		t.Fatalf("duplicate lost hint: %d %q", code, err)
	}
	if e.active != old {
		t.Fatal("duplicate altered active configuration")
	}
}

func TestRunDetachedRequiresSlug(t *testing.T) {
	d, _, _ := fixture(t)
	d.Git = testGit{root: "/work/tree"}
	if code, _, err := invoke(d, "add", "3000"); code == 0 || !strings.Contains(err, "slug") {
		t.Fatalf("detached: %d %q", code, err)
	}
	if code, _, err := invoke(d, "add", "3000", "detached"); code != 0 {
		t.Fatalf("explicit: %s", err)
	}
}

func TestUpProvisionsInvalidCertificate(t *testing.T) {
	for _, tc := range []struct {
		name              string
		names             []string
		before, after     time.Time
		mismatch, missing bool
	}{
		{"missing", nil, time.Time{}, time.Time{}, false, true},
		{"mismatched", []string{"*.wtree.dev"}, time.Now().Add(-time.Hour), time.Now().Add(time.Hour), true, false},
		{"specific only", []string{"probe.wtree.dev"}, time.Now().Add(-time.Hour), time.Now().Add(time.Hour), false, false},
		{"wrong name", []string{"*.other.dev"}, time.Now().Add(-time.Hour), time.Now().Add(time.Hour), false, false},
		{"expired", []string{"*.wtree.dev"}, time.Now().Add(-2 * time.Hour), time.Now().Add(-time.Hour), false, false},
		{"not yet valid", []string{"*.wtree.dev"}, time.Now().Add(time.Hour), time.Now().Add(2 * time.Hour), false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, e, r := fixture(t)
			d.Paths.Cert = filepath.Join(d.Paths.Dir, "tls", "fullchain.pem")
			d.Paths.Key = filepath.Join(d.Paths.Dir, "tls", "privkey.pem")
			if err := os.MkdirAll(filepath.Dir(d.Paths.Cert), 0700); err != nil {
				t.Fatal(err)
			}
			if tc.missing {
				os.Remove(d.Paths.Key)
			} else {
				testCertificate(t, d.Paths, tc.names, tc.before, tc.after, tc.mismatch)
			}
			if code, _, err := invoke(d, "add", "3000"); code != 0 {
				t.Fatalf("up should self-heal the certificate: %d %q", code, err)
			}
			if err := validateCertificate(d.Paths); err != nil {
				t.Fatalf("provisioned certificate fails validation: %v", err)
			}
			routes, err := r.List(context.Background())
			if err != nil || len(routes) != 1 || e.state != ContainerRunning {
				t.Fatalf("route not active: %v %v %v", routes, err, e.state)
			}
		})
	}
}

func TestRunRollbackActivationFailures(t *testing.T) {
	for _, failure := range []string{"validate", "reload", "start"} {
		t.Run(failure, func(t *testing.T) {
			d, e, r := fixture(t)
			if code, _, err := invoke(d, "add", "3000", "one"); code != 0 {
				t.Fatal(err)
			}
			original, err := os.ReadFile(d.Paths.Config)
			if err != nil {
				t.Fatal(err)
			}
			active := e.active
			if failure == "start" {
				e.state = ContainerStopped
			}
			e.fail = failure
			if code, _, err := invoke(d, "add", "4000", "two"); code == 0 {
				t.Fatalf("%s unexpectedly succeeded: %s", failure, err)
			}
			config, err := os.ReadFile(d.Paths.Config)
			if err != nil || !bytes.Equal(config, original) {
				t.Fatalf("config not restored: %s %v", config, err)
			}
			if failure != "start" && e.active != active {
				t.Fatal("active configuration changed")
			}
			routes, err := r.List(context.Background())
			if err != nil || len(routes) != 1 || routes[0].Slug != "one" {
				t.Fatalf("routes: %v %v", routes, err)
			}
		})
	}
}

func TestRunRollbackRegistryCommitFailure(t *testing.T) {
	d, e, r := fixture(t)
	if code, _, err := invoke(d, "add", "3000", "one"); code != 0 {
		t.Fatal(err)
	}
	old, err := os.ReadFile(d.Paths.Config)
	if err != nil {
		t.Fatal(err)
	}
	active := e.active
	originalPath := r.path
	e.onReload = func() { r.path = d.Paths.Dir }
	code, _, message := invoke(d, "add", "4000", "two")
	r.path = originalPath
	if code == 0 {
		t.Fatalf("commit unexpectedly succeeded: %s", message)
	}
	config, err := os.ReadFile(d.Paths.Config)
	if err != nil || !bytes.Equal(old, config) || e.active != active {
		t.Fatalf("failed to compensate: %v active=%q", err, e.active)
	}
	routes, err := r.List(context.Background())
	if err != nil || len(routes) != 1 || routes[0].Slug != "one" {
		t.Fatalf("registry: %v %v", routes, err)
	}
}

func TestRunFirstStartFailureRestoresAbsence(t *testing.T) {
	for _, failure := range []string{"start", "validate", "exited"} {
		t.Run(failure, func(t *testing.T) {
			d, e, r := fixture(t)
			e.fail = failure
			if code, _, err := invoke(d, "add", "3000"); code == 0 {
				t.Fatalf("unexpected success: %s", err)
			}
			if _, err := os.Stat(d.Paths.Config); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("candidate remains: %v", err)
			}
			if e.state != ContainerAbsent {
				t.Fatalf("container remains: %v", e.state)
			}
			if routes, err := r.List(context.Background()); err != nil || len(routes) != 0 {
				t.Fatalf("routes: %v %v", routes, err)
			}
		})
	}
}

func TestRunDownCommitFailureRestoresRoute(t *testing.T) {
	d, e, r := fixture(t)
	if code, _, err := invoke(d, "add", "3000", "one"); code != 0 {
		t.Fatal(err)
	}
	old, err := os.ReadFile(d.Paths.Config)
	if err != nil {
		t.Fatal(err)
	}
	active := e.active
	originalPath := r.path
	// Last-route removal stops the proxy (not reloads), so hook Stop to corrupt
	// the registry path and force a commit failure after activate succeeds.
	e.stopHook = func() { r.path = d.Paths.Dir }
	code, _, message := invoke(d, "remove", "one")
	r.path = originalPath
	if code == 0 {
		t.Fatalf("commit unexpectedly succeeded: %s", message)
	}
	config, err := os.ReadFile(d.Paths.Config)
	if err != nil || !bytes.Equal(old, config) || e.active != active {
		t.Fatalf("failed to restore: %v", err)
	}
	routes, err := r.List(context.Background())
	if err != nil || len(routes) != 1 || routes[0].Slug != "one" {
		t.Fatalf("registry: %v %v", routes, err)
	}
}

func TestRunReportsCompensationFailure(t *testing.T) {
	d, e, _ := fixture(t)
	e.fail = "start"
	e.stopError = true
	if code, _, err := invoke(d, "add", "3000"); code == 0 || !strings.Contains(err, "startup failed") || !strings.Contains(err, "compensation failed") || !strings.Contains(err, "cannot remove") {
		t.Fatalf("missing failure details: %d %q", code, err)
	}
}

func TestDownSucceedsEvenIfThresholdRestoreFails(t *testing.T) {
	d, e, r := fixture(t)
	route := Route{Slug: "alpha", Port: 8080, Worktree: "/work/alpha"}
	if err := r.Register(route); err != nil {
		t.Fatal(err)
	}
	config, _ := RenderCaddyfile([]Route{route})
	if err := os.WriteFile(d.Paths.Config, config, 0600); err != nil {
		t.Fatal(err)
	}
	e.state = ContainerRunning
	cur, err := CurrentThreshold()
	if err != nil || cur == 0 {
		t.Skipf("no threshold management on this host: %v", err)
	}
	// Simulate wtree having lowered the threshold earlier: a marker whose
	// original differs from the current value forces restore to call sudo.
	original := cur + 1
	if original > 65535 {
		original = cur - 1
	}
	writeTestMarker(t, d.Paths, original)
	var sudoCalls [][]string
	d.Sudo = func(args ...string) error { sudoCalls = append(sudoCalls, args); return errors.New("sudo unavailable") }
	var out, errOut bytes.Buffer
	code := Run(context.Background(), []string{"remove", "alpha"}, &out, &errOut, d)
	if code != 0 {
		t.Fatalf("down must succeed even if restore fails: %d %q", code, errOut.String())
	}
	routes, _ := r.List(context.Background())
	if len(routes) != 0 {
		t.Fatalf("route not removed: %v", routes)
	}
	if len(sudoCalls) == 0 {
		t.Fatal("restore did not attempt sudo")
	}
}

func TestRunStatusAndMissingDownWithoutEngine(t *testing.T) {
	d, _, _ := fixture(t)
	d.Engine = nil
	if code, out, err := invoke(d, "status"); code != 0 || out != "Proxy: down\nNo routes\n" {
		t.Fatalf("status: code=%d out=%q err=%q", code, out, err)
	}
	if code, _, err := invoke(d, "remove", "missing"); code != 0 {
		t.Fatalf("down: %s", err)
	}
	if _, err := os.Stat(d.Paths.Registry); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing down wrote registry: %v", err)
	}
}

func TestStatusReportsStaleWithHint(t *testing.T) {
	d, _, r := fixture(t)
	if err := r.Register(Route{Slug: "alpha", Port: 8080, Worktree: "/work/alpha"}); err != nil {
		t.Fatal(err)
	}
	e := &recordingEngine{state: ContainerAbsent, startErr: errors.New("bind: address already in use")}
	d.Engine = func(context.Context) (LifecycleEngine, error) {
		t.Fatal("status must not reconcile")
		return e, nil
	}
	d.Relay.Probe = func(context.Context) error { return errors.New("proxy down") }
	var out, errOut bytes.Buffer
	code := Run(context.Background(), []string{"status"}, &out, &errOut, d)
	if code != 1 {
		t.Fatalf("exit = %d, want 1", code)
	}
	if !strings.Contains(out.String(), "stale (proxy down)") {
		t.Fatalf("missing stale marker: %s", out.String())
	}
	if !strings.Contains(out.String(), "wtree start") {
		t.Fatalf("missing start hint: %s", out.String())
	}
	if len(e.calls) != 0 {
		t.Fatalf("status changed engine state: %v", e.calls)
	}
}

func TestStatusReportsUnreachableRoute(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()

	d, _, r := fixture(t)
	if err := r.Register(Route{Slug: "alpha", Port: uint16(port), Worktree: "/work/alpha"}); err != nil {
		t.Fatal(err)
	}
	config, err := RenderCaddyfile([]Route{{Slug: "alpha", Port: uint16(port), Worktree: "/work/alpha"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(d.Paths.Config, config, 0600); err != nil {
		t.Fatal(err)
	}
	e := &recordingEngine{state: ContainerRunning}
	d.Engine = func(context.Context) (LifecycleEngine, error) { return e, nil }
	d.Relay.Probe = func(context.Context) error { return nil }
	d.OriginProbe = probeRouteOrigin
	var out, errOut bytes.Buffer
	code := Run(context.Background(), []string{"status"}, &out, &errOut, d)
	if code != 1 || !strings.Contains(out.String(), "stale (upstream down)") {
		t.Fatalf("code=%d out=%s", code, out.String())
	}
	if !strings.Contains(out.String(), "127.0.0.1:"+strconv.Itoa(port)) || !strings.Contains(out.String(), "start the route server") {
		t.Fatalf("missing unreachable-route hint: %s", out.String())
	}
}

func TestStatusServingExitsZero(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	port := listener.Addr().(*net.TCPAddr).Port

	d, _, r := fixture(t)
	if err := r.Register(Route{Slug: "alpha", Port: uint16(port), Worktree: "/work/alpha"}); err != nil {
		t.Fatal(err)
	}
	config, err := RenderCaddyfile([]Route{{Slug: "alpha", Port: uint16(port), Worktree: "/work/alpha"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(d.Paths.Config, config, 0600); err != nil {
		t.Fatal(err)
	}
	e := &recordingEngine{state: ContainerRunning}
	d.Engine = func(context.Context) (LifecycleEngine, error) { return e, nil }
	d.Relay.Probe = func(context.Context) error { return nil }
	var out, errOut bytes.Buffer
	code := Run(context.Background(), []string{"status"}, &out, &errOut, d)
	if code != 0 || !strings.Contains(out.String(), "serving") {
		t.Fatalf("code=%d out=%s", code, out.String())
	}
}

func TestDownReconcilesBeforeRemovingRoute(t *testing.T) {
	d, e, r := fixture(t)
	route := Route{Slug: "alpha", Port: 8080, Worktree: "/work/alpha"}
	if err := r.Register(route); err != nil {
		t.Fatal(err)
	}
	stale := []byte("not the registry-derived Caddyfile")
	if err := os.WriteFile(d.Paths.Config, stale, 0600); err != nil {
		t.Fatal(err)
	}
	e.state = ContainerRunning

	reloaded := false
	e.onReload = func() { reloaded = true }
	code, _, errOut := invoke(d, "remove", "alpha")
	if code != 0 {
		t.Fatalf("down: %d %q", code, errOut)
	}
	if !reloaded {
		t.Fatal("down did not reconcile stale Caddyfile before removal")
	}
	routes, err := r.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(routes) != 0 {
		t.Fatalf("route remains after down: %v", routes)
	}
}

func TestUpReconcilesBeforeAddingRoute(t *testing.T) {
	d, e, r := fixture(t)
	route := Route{Slug: "existing", Port: 8080, Worktree: "/work/existing"}
	if err := r.Register(route); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(d.Paths.Config, []byte("stale config"), 0600); err != nil {
		t.Fatal(err)
	}
	e.state = ContainerRunning
	reloaded := false
	e.onReload = func() { reloaded = true }

	code, _, errOut := invoke(d, "add", "3000", "new")
	if code != 0 {
		t.Fatalf("up: %d %q", code, errOut)
	}
	if !reloaded {
		t.Fatal("up did not reconcile stale Caddyfile before adding route")
	}
}

func TestProxyEnsureUsesRelayManager(t *testing.T) {
	called := false
	d := Dependencies{Relay: &RelayManager{Ensure: func(context.Context) error {
		called = true
		return nil
	}}}
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}

	code := Run(context.Background(), []string{"start"}, stdout, stderr, d)
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %q", code, stderr.String())
	}
	if !called {
		t.Fatal("start did not call relay manager")
	}
}

func TestProxyEnsureSurfacesRelayLaunchError(t *testing.T) {
	d := Dependencies{Relay: &RelayManager{Ensure: func(context.Context) error {
		return &RelayLaunchError{Err: errors.New("sudo: a password is required")}
	}}}
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}

	code := Run(context.Background(), []string{"start"}, stdout, stderr, d)
	if code != 1 || !strings.Contains(stderr.String(), "sudo: a password is required") {
		t.Fatalf("exit=%d stderr=%q, want relay launch error", code, stderr.String())
	}
}

func TestDefaultDependenciesConfigureRelayProbe(t *testing.T) {
	t.Setenv("WTREE_CONFIG_DIR", t.TempDir())
	deps, err := DefaultDependencies()
	if err != nil {
		t.Fatal(err)
	}
	if deps.Platform != runtime.GOOS {
		t.Fatalf("platform = %q, want %q", deps.Platform, runtime.GOOS)
	}
	if deps.Relay == nil || deps.Relay.Probe == nil {
		t.Fatal("default dependencies do not configure relay probing")
	}
}

func TestUpFailsWhenDarwinRelayUnavailable(t *testing.T) {
	d, _, r := fixture(t)
	d.Platform = "darwin"
	probeCalled := false
	engineCalled := false
	d.Relay = &RelayManager{Probe: func(context.Context) error {
		probeCalled = true
		return errors.New("connection refused")
	}}
	d.Engine = func(context.Context) (LifecycleEngine, error) {
		engineCalled = true
		return nil, errors.New("container engine must not be used on macOS")
	}

	code, _, errOut := invoke(d, "add", "3000", "mac-route")
	if code != 1 || !strings.Contains(errOut, "wtree start") {
		t.Fatalf("up exit=%d stderr=%q, want relay setup guidance", code, errOut)
	}
	routes, err := r.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(routes) != 0 {
		t.Fatalf("route was registered while relay was unavailable: %v", routes)
	}
	if !probeCalled {
		t.Fatal("up did not probe the macOS relay")
	}
	if engineCalled {
		t.Fatal("up called the container engine on macOS")
	}
}

func TestDownRemovesDarwinRouteWhenRelayUnavailable(t *testing.T) {
	d, _, r := fixture(t)
	d.Platform = "darwin"
	if err := r.Register(Route{Slug: "alpha", Port: 8080, Worktree: "/work/alpha"}); err != nil {
		t.Fatal(err)
	}
	probeCalled := false
	engineCalled := false
	d.Relay = &RelayManager{Probe: func(context.Context) error {
		probeCalled = true
		return errors.New("connection refused")
	}}
	d.Engine = func(context.Context) (LifecycleEngine, error) {
		engineCalled = true
		return nil, errors.New("container engine must not be used on macOS")
	}

	code, _, errOut := invoke(d, "remove", "alpha")
	if code != 0 {
		t.Fatalf("down exit=%d stderr=%q", code, errOut)
	}
	routes, err := r.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(routes) != 0 {
		t.Fatalf("route remains after down: %v", routes)
	}
	if probeCalled || engineCalled {
		t.Fatalf("down dependencies called: probe=%t engine=%t", probeCalled, engineCalled)
	}
}

func TestStatusReportsDarwinRelayUnavailable(t *testing.T) {
	d, _, r := fixture(t)
	d.Platform = "darwin"
	if err := r.Register(Route{Slug: "alpha", Port: 8080, Worktree: "/work/alpha"}); err != nil {
		t.Fatal(err)
	}
	probeCalled := false
	engineCalled := false
	d.Relay = &RelayManager{Probe: func(context.Context) error {
		probeCalled = true
		return errors.New("connection refused")
	}}
	d.Engine = func(context.Context) (LifecycleEngine, error) {
		engineCalled = true
		return nil, errors.New("container engine must not be used on macOS")
	}

	code, out, _ := invoke(d, "status")
	if code != 1 || !strings.Contains(out, "stale (proxy down)") || !strings.Contains(out, "wtree start") {
		t.Fatalf("status exit=%d output=%q, want stale relay status and setup hint", code, out)
	}
	if !probeCalled {
		t.Fatal("status did not probe the macOS relay")
	}
	if engineCalled {
		t.Fatal("status called the container engine on macOS")
	}
}

func TestRelayHelperRejectsMissingArguments(t *testing.T) {
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	code := Run(context.Background(), []string{"relay-helper"}, stdout, stderr, Dependencies{})
	if code != 1 || !strings.Contains(stderr.String(), "relay helper requires") {
		t.Fatalf("exit=%d stderr=%q, want relay helper argument error", code, stderr.String())
	}
}

func TestMachineStartAndStopLinux(t *testing.T) {
	d, _, r := fixture(t)
	d.Platform = "linux"
	started, stopped := false, false
	d.Relay = &RelayManager{
		Ensure: func(context.Context) error { started = true; return nil },
		Stop:   func(context.Context) error { stopped = true; return nil },
	}

	code, out, errOut := invoke(d, "start")
	if code != 0 || !started {
		t.Fatalf("machine start with no routes: %d %q", code, errOut)
	}

	route := Route{Slug: "alpha", Port: 8080, Worktree: "/work/alpha"}
	if err := r.Register(route); err != nil {
		t.Fatal(err)
	}
	code, out, errOut = invoke(d, "start")
	if code != 0 || !strings.Contains(out, "HTTPS proxy ready") {
		t.Fatalf("machine start with route: code=%d out=%q err=%q", code, out, errOut)
	}

	code, out, errOut = invoke(d, "stop")
	if code != 0 || !strings.Contains(out, "HTTPS proxy stopped") {
		t.Fatalf("machine stop: code=%d out=%q err=%q", code, out, errOut)
	}
	if !stopped {
		t.Fatal("relay stop was not called")
	}
	if routes, err := r.List(context.Background()); err != nil || len(routes) != 1 {
		t.Fatalf("machine stop changed routes: %v %v", routes, err)
	}
}

func TestMachineStartDarwinUsesRelay(t *testing.T) {
	d, _, _ := fixture(t)
	d.Platform = "darwin"
	called := false
	d.Relay = &RelayManager{Ensure: func(context.Context) error {
		called = true
		return nil
	}, Stop: func(context.Context) error { return nil }}

	code, out, errOut := invoke(d, "start")
	if code != 0 || !strings.Contains(out, "HTTPS proxy ready") || !called {
		t.Fatalf("darwin machine start: code=%d out=%q err=%q relay=%t", code, out, errOut, called)
	}

	code, out, errOut = invoke(d, "stop")
	if code != 0 || !strings.Contains(out, "HTTPS proxy stopped") {
		t.Fatalf("darwin machine stop: code=%d out=%q err=%q", code, out, errOut)
	}
}
