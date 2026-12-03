package wtree

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/darianbr/worktree/internal/wtree/gateway"
)

func nativeFixture(t *testing.T) (Paths, *Registry, *RelayManager, string) {
	t.Helper()
	// Unix socket path lengths are limited; avoid the long per-test directory.
	dir, err := os.MkdirTemp(os.Getenv("TMPDIR"), "wtree-native-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	p := Paths{Dir: dir, Cert: filepath.Join(dir, "tls", "fullchain.pem"), Key: filepath.Join(dir, "tls", "privkey.pem"), Registry: filepath.Join(dir, "routes.json")}
	registry, err := OpenRegistry(p.Registry)
	if err != nil {
		t.Fatal(err)
	}
	reserve, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := reserve.Addr().String()
	reserve.Close()
	var wg sync.WaitGroup
	launch := func(_ context.Context, ticket string) error {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := runRelayWithTicket(p.Registry, ticket, func(ready func()) error {
				listener, err := net.Listen("tcp4", address)
				if err != nil {
					return err
				}
				defer listener.Close()
				return serveNativeRelayReady(listener, p.Cert, p.Key, p.Registry, ready)
			}); err != nil {
				t.Errorf("relay: %v", err)
			}
		}()
		return nil
	}
	manager := newNativeRelayManager(p, address, launch, io.Discard)
	t.Cleanup(func() {
		if err := manager.Stop(context.Background()); err != nil {
			t.Errorf("stop: %v", err)
		}
		wg.Wait()
	})
	return p, registry, manager, address
}

func TestRelayRegistryMissingVsNoMatch(t *testing.T) {
	registryFile := filepath.Join(t.TempDir(), "routes.json")

	request := func() *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest("GET", "http://missing.wtree.dev/hello", nil)
		r.Host = "missing.wtree.dev"
		w := httptest.NewRecorder()
		relayHandler(registryFile).ServeHTTP(w, r)
		return w
	}

	missing := request()
	if missing.Code != http.StatusServiceUnavailable {
		t.Fatalf("missing registry: got %d %q, want 503", missing.Code, missing.Body.String())
	}
	if !strings.Contains(missing.Body.String(), "Gateway unavailable") || !strings.Contains(missing.Body.String(), `<code class="hint">Run wtree status to inspect the route registry.</code>`) {
		t.Fatalf("missing registry body: %q", missing.Body.String())
	}

	if err := os.WriteFile(registryFile, []byte(`{"version":1,"routes":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	noMatch := request()
	if noMatch.Code != http.StatusNotFound {
		t.Fatalf("valid registry with no match: got %d %q, want 404", noMatch.Code, noMatch.Body.String())
	}
	if !strings.Contains(noMatch.Body.String(), "Route not found") || !strings.Contains(noMatch.Body.String(), `<code class="hint">wtree add &lt;port&gt; missing</code>`) {
		t.Fatalf("no-match body: %q", noMatch.Body.String())
	}
}

func TestNativeRelayLifecycleAndHTTPSRoutes(t *testing.T) {
	p, registry, manager, address := nativeFixture(t)
	ctx := context.Background()
	// Concurrent starts must share one instance and provision TLS only once.
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); errs <- manager.Ensure(ctx) }()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	ca, err := os.ReadFile(filepath.Join(p.Dir, "tls", "ca.pem"))
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		t.Fatal("invalid CA")
	}
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", address)
	}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 3 * time.Second}
	request := func(host string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest("GET", "https://"+host+"/hello?x=1", nil)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	if code, body := request("unknown.wtree.dev"); code != 503 || !strings.Contains(body, "Gateway unavailable") || !strings.Contains(body, `<code class="hint">Run wtree status to inspect the route registry.</code>`) {
		t.Fatalf("missing registry: %d %q", code, body)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "%s %s %s %s", r.Host, r.URL.RequestURI(), r.Header.Get("X-Forwarded-Proto"), r.Header.Get("X-Forwarded-Host"))
	}))
	defer upstream.Close()
	_, portText, _ := net.SplitHostPort(strings.TrimPrefix(upstream.URL, "http://"))
	port, _ := strconv.Atoi(portText)
	if err := registry.Register(Route{Slug: "alpha", Port: uint16(port), Worktree: "/a"}); err != nil {
		t.Fatal(err)
	}
	if err := registry.Register(Route{Slug: "beta", Port: uint16(port), Worktree: "/b"}); err != nil {
		t.Fatal(err)
	}
	for _, slug := range []string{"alpha", "beta"} {
		code, body := request(slug + ".wtree.dev")
		want := slug + ".wtree.dev /hello?x=1 https " + slug + ".wtree.dev"
		if code != 200 || body != want {
			t.Fatalf("%s: %d %q want %q", slug, code, body, want)
		}
	}
	// Direct HTTP tests reject unqualified and malformed Host values rather
	// than matching a slug outside the wtree.dev domain.
	for _, host := range []string{"alpha", "alpha.other.dev", "foo.alpha.wtree.dev", "alpha.wtree.dev:bad:port"} {
		r := httptest.NewRequest("GET", "http://example/", nil)
		r.Host = host
		w := httptest.NewRecorder()
		relayHandler(p.Registry).ServeHTTP(w, r)
		if w.Code != 404 {
			t.Fatalf("host %q got %d", host, w.Code)
		}
		if !strings.Contains(w.Body.String(), `<code class="hint">wtree add &lt;port&gt; &lt;slug&gt;</code>`) {
			t.Fatalf("host %q hint: %q", host, w.Body.String())
		}
	}
	if _, err := registry.Remove("alpha"); err != nil {
		t.Fatal(err)
	}
	if code, _ := request("alpha.wtree.dev"); code != 404 {
		t.Fatalf("removed route: %d", code)
	}
	upstream.Close()
	if code, body := request("beta.wtree.dev"); code != 502 || !strings.Contains(body, "Upstream unavailable") || !strings.Contains(body, "start the server on port "+portText) {
		t.Fatalf("remaining downstream upstream: %d %q", code, body)
	}
	if err := manager.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if err := manager.Probe(ctx); err == nil {
		t.Fatal("stopped relay reports ready")
	}
	if routes, err := registry.List(ctx); err != nil || len(routes) != 1 {
		t.Fatalf("stop modified routes: %v %v", routes, err)
	}
	restartedUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "beta restarted")
	}))
	defer restartedUpstream.Close()
	_, restartedPortText, _ := net.SplitHostPort(strings.TrimPrefix(restartedUpstream.URL, "http://"))
	restartedPort, _ := strconv.Atoi(restartedPortText)
	if _, err := registry.Remove("beta"); err != nil {
		t.Fatal(err)
	}
	if err := registry.Register(Route{Slug: "beta", Port: uint16(restartedPort), Worktree: "/b"}); err != nil {
		t.Fatal(err)
	}
	if err := manager.Ensure(ctx); err != nil {
		t.Fatal(err)
	}
	if code, body := request("beta.wtree.dev"); code != 200 || body != "beta restarted" {
		t.Fatalf("restart: %d %q", code, body)
	}
}

func TestNativeRelayWebSocketUpgrade(t *testing.T) {
	p, registry, manager, address := nativeFixture(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.(http.Hijacker)
		c, b, err := h.Hijack()
		if err != nil {
			return
		}
		defer c.Close()
		fmt.Fprint(b, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
		b.Flush()
		line, _ := b.ReadString('\n')
		fmt.Fprint(b, line)
		b.Flush()
	}))
	defer upstream.Close()
	_, portText, _ := net.SplitHostPort(strings.TrimPrefix(upstream.URL, "http://"))
	port, _ := strconv.Atoi(portText)
	if err := registry.Register(Route{Slug: "ws", Port: uint16(port), Worktree: "/a"}); err != nil {
		t.Fatal(err)
	}
	if err := manager.Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	ca, err := os.ReadFile(filepath.Join(p.Dir, "tls", "ca.pem"))
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(ca)
	conn, err := tls.DialWithDialer(&net.Dialer{Timeout: time.Second}, "tcp", address, &tls.Config{RootCAs: roots, ServerName: "ws.wtree.dev", MinVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(3 * time.Second))
	fmt.Fprint(conn, "GET / HTTP/1.1\r\nHost: ws.wtree.dev\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
	reader := bufio.NewReader(conn)
	resp, err := http.ReadResponse(reader, nil)
	if err != nil || resp.StatusCode != 101 {
		t.Fatalf("upgrade: %v %v", resp, err)
	}
	fmt.Fprint(conn, "hello\n")
	line, err := reader.ReadString('\n')
	if err != nil || line != "hello\n" {
		t.Fatalf("echo %q %v", line, err)
	}
}

func TestNativeRelayConflictDoesNotTouchListener(t *testing.T) {
	p, _, _, _ := nativeFixture(t)
	other, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	called := false
	manager := newNativeRelayManager(p, other.Addr().String(), func(context.Context, string) error { called = true; return nil }, io.Discard)
	if err := manager.Ensure(context.Background()); err == nil || !strings.Contains(err.Error(), "already in use") {
		t.Fatalf("conflict: %v", err)
	}
	if called {
		t.Fatal("launched over another listener")
	}
}

func TestNativeRelayDetectsCertificateRotation(t *testing.T) {
	p, _, manager, _ := nativeFixture(t)
	ctx := context.Background()
	if err := manager.Ensure(ctx); err != nil {
		t.Fatal(err)
	}
	testCertificate(t, p, []string{"*.wtree.dev"}, time.Now().Add(-time.Hour), time.Now().Add(time.Hour), false)
	if err := manager.Probe(ctx); err == nil || !strings.Contains(err.Error(), "restart relay") {
		t.Fatalf("rotation probe: %v", err)
	}
	if err := manager.Ensure(ctx); err == nil || !strings.Contains(err.Error(), "wtree stop") {
		t.Fatalf("rotation ensure: %v", err)
	}
	if err := manager.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if err := manager.Ensure(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestNativeRelayMalformedRegistryFailsClosed(t *testing.T) {
	p, _, manager, address := nativeFixture(t)
	if err := manager.Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.Registry, []byte("not json"), 0600); err != nil {
		t.Fatal(err)
	}
	ca, err := os.ReadFile(filepath.Join(p.Dir, "tls", "ca.pem"))
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(ca)
	conn, err := tls.DialWithDialer(&net.Dialer{Timeout: time.Second}, "tcp", address, &tls.Config{RootCAs: roots, ServerName: "alpha.wtree.dev", MinVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprint(conn, "GET / HTTP/1.1\r\nHost: alpha.wtree.dev\r\nConnection: close\r\n\r\n")
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil || resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("malformed registry: %v %v", resp, err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "Gateway unavailable") || !strings.Contains(string(body), `<code class="hint">Run wtree status to inspect the route registry.</code>`) {
		t.Fatalf("malformed registry body: %q", body)
	}
}

func TestGatewayTemplateEscapesDynamicValues(t *testing.T) {
	w := httptest.NewRecorder()
	err := gateway.Render(w, http.StatusNotFound, gateway.Page{
		Status:  "404",
		Title:   "<script>alert(1)</script>",
		Message: "<img src=x onerror=alert(2)>",
		Hint:    "<b>wtree add unsafe</b>",
	})
	if err != nil {
		t.Fatal(err)
	}
	body := w.Body.String()
	if strings.Contains(body, "<script>") || strings.Contains(body, "<img") || strings.Contains(body, "<b>") {
		t.Fatalf("dynamic values were not HTML escaped: %q", body)
	}
	if !strings.Contains(body, "&lt;script&gt;") || !strings.Contains(body, "&lt;img") || !strings.Contains(body, "&lt;b&gt;") {
		t.Fatalf("escaped dynamic values missing: %q", body)
	}
}

func TestNativeLinuxRouteLifecycleAvoidsEngineAndSysctl(t *testing.T) {
	d, _, registry := fixture(t)
	d.Platform = "linux"
	started, stopped := false, false
	d.Relay = &RelayManager{
		Ensure: func(context.Context) error { started = true; return nil },
		Probe:  func(context.Context) error { return nil },
		Stop:   func(context.Context) error { stopped = true; return nil },
	}
	d.Engine = func(context.Context) (LifecycleEngine, error) { t.Fatal("container engine called"); return nil, nil }
	d.Sudo = func(...string) error { t.Fatal("sysctl called"); return nil }
	if code, _, err := invoke(d, "add", "3000", "native"); code != 0 || !started {
		t.Fatalf("up: %d %s", code, err)
	}
	if code, out, err := invoke(d, "status"); code != 0 || !strings.Contains(out, "serving") {
		t.Fatalf("status: %d %s %s", code, out, err)
	}
	if code, _, err := invoke(d, "stop"); code != 0 || !stopped {
		t.Fatalf("stop: %d %s", code, err)
	}
	d.Relay.Probe = func(context.Context) error { return fmt.Errorf("relay down") }
	if code, _, err := invoke(d, "remove", "native"); code != 0 {
		t.Fatalf("offline down: %d %s", code, err)
	}
	if routes, err := registry.List(context.Background()); err != nil || len(routes) != 0 {
		t.Fatalf("remaining routes: %v %v", routes, err)
	}
}
