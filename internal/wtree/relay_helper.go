package wtree

import (
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/darianbr/worktree/internal/wtree/gateway"
)

// RelaySocket is the already-bound loopback socket passed across the
// privilege-drop boundary. The serving implementation may be platform-specific.
type RelaySocket interface {
	Close() error
}

// RelayHelperHooks isolate network binding, credential transition, and serving
// so privilege-drop ordering can be verified without binding port 443.
type RelayHelperHooks struct {
	Bind  func(string) (RelaySocket, error)
	Drop  func(uid, gid int) error
	Serve func(RelaySocket) error
}

// RunRelayHelper always binds before dropping privileges. A failed drop closes
// the socket and prevents serving from starting.
func RunRelayHelper(uid, gid int, hooks RelayHelperHooks) error {
	if uid <= 0 || gid <= 0 {
		return errors.New("relay helper requires a non-root UID and GID")
	}
	if hooks.Bind == nil || hooks.Drop == nil || hooks.Serve == nil {
		return errors.New("relay helper bind, drop, and serve hooks are required")
	}
	socket, err := hooks.Bind("127.0.0.1:443")
	if err != nil {
		return fmt.Errorf("bind relay on 127.0.0.1:443: %w", err)
	}
	if err := hooks.Drop(uid, gid); err != nil {
		_ = socket.Close()
		return fmt.Errorf("drop relay privileges: %w", err)
	}
	if err := hooks.Serve(socket); err != nil {
		_ = socket.Close()
		return fmt.Errorf("serve relay: %w", err)
	}
	return nil
}

// ProductionRelayHelperHooks binds TCP 127.0.0.1:443 and drops supplementary
// groups, GID, then UID. Serving is supplied by the platform relay command.
func ProductionRelayHelperHooks(serve func(RelaySocket) error) RelayHelperHooks {
	return RelayHelperHooks{
		Bind: func(address string) (RelaySocket, error) {
			return net.Listen("tcp4", address)
		},
		Drop: func(uid, gid int) error {
			// syscall.Setgroups applies the Linux credential change to every Go
			// thread; x/sys/unix.Setgroups only changes the calling thread.
			if err := syscall.Setgroups([]int{}); err != nil {
				return err
			}
			if err := syscall.Setgid(gid); err != nil {
				return err
			}
			if err := syscall.Setuid(uid); err != nil {
				return err
			}
			return nil
		},
		Serve: serve,
	}
}

// RunRelayServer starts the privileged relay helper. It is kept behind
// the hidden `relay-helper` subcommand and is never started by the
// unprivileged main process directly.
func RunRelayServer(uid, gid int, certFile, keyFile, registryFile string) error {
	return runRelayServer(uid, gid, certFile, keyFile, registryFile, func() {})
}

// RunGuardedRelayServer is the detached helper entry point. The ticket prevents
// a delayed sudo child from binding after its initiating start has been stopped.
func RunGuardedRelayServer(uid, gid int, certFile, keyFile, registryFile, ticket string) error {
	return runRelayWithTicket(registryFile, ticket, func(ready func()) error {
		return runRelayServer(uid, gid, certFile, keyFile, registryFile, ready)
	})
}

func runRelayServer(uid, gid int, certFile, keyFile, registryFile string, ready func()) error {
	hooks := ProductionRelayHelperHooks(func(socket RelaySocket) error {
		listener, ok := socket.(net.Listener)
		if !ok {
			return errors.New("relay socket does not implement net.Listener")
		}
		return serveNativeRelayReady(listener, certFile, keyFile, registryFile, ready)
	})
	return RunRelayHelper(uid, gid, hooks)
}

func relayHandler(registryFile string) http.Handler {
	handler := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		host := strings.ToLower(req.Host)
		if strings.Contains(host, ":") {
			var err error
			host, _, err = net.SplitHostPort(host)
			if err != nil {
				_ = gateway.Render(w, http.StatusNotFound, gateway.Page{Status: "404", Title: "Route not found", Message: "This hostname is not managed by wtree.", Hint: "wtree add"})
				return
			}
		}
		host = strings.TrimSuffix(host, ".")
		if !strings.HasSuffix(host, ".wtree.dev") {
			_ = gateway.Render(w, http.StatusNotFound, gateway.Page{Status: "404", Title: "Route not found", Message: "This hostname is not managed by wtree.", Hint: "wtree add"})
			return
		}
		host = strings.TrimSuffix(host, ".wtree.dev")
		if slug, err := ResolveSlug(host, ""); err != nil || slug != host {
			_ = gateway.Render(w, http.StatusNotFound, gateway.Page{Status: "404", Title: "Route not found", Message: "This wtree hostname is not a valid route.", Hint: "wtree add"})
			return
		}
		data, err := os.ReadFile(registryFile)
		if errors.Is(err, os.ErrNotExist) {
			_ = gateway.Render(w, http.StatusNotFound, gateway.Page{Status: "404", Title: "Route not found", Message: "No route is registered for this hostname.", Hint: "wtree add " + host})
			return
		}
		if err != nil {
			_ = gateway.Render(w, http.StatusServiceUnavailable, gateway.Page{Status: "503", Title: "Gateway unavailable", Message: "The wtree route registry is unavailable.", Hint: "wtree start"})
			return
		}
		var file struct {
			Version int     `json:"version"`
			Routes  []Route `json:"routes"`
		}
		if err := json.Unmarshal(data, &file); err != nil || file.Version != 1 {
			_ = gateway.Render(w, http.StatusServiceUnavailable, gateway.Page{Status: "503", Title: "Gateway unavailable", Message: "The wtree route registry is unavailable.", Hint: "wtree start"})
			return
		}
		for _, route := range file.Routes {
			if route.Slug == host && route.Port != 0 {
				target, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", route.Port))
				proxy := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
					r.SetURL(target)
					r.Out.Host = r.In.Host
					r.SetXForwarded()
				}, ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
					_ = gateway.Render(w, http.StatusBadGateway, gateway.Page{Status: "502", Title: "Upstream unavailable", Message: "The route is active, but its upstream server is not responding.", Hint: fmt.Sprintf("start the server on port %d", route.Port)})
				}}
				proxy.ServeHTTP(w, req)
				return
			}
		}
		_ = gateway.Render(w, http.StatusNotFound, gateway.Page{Status: "404", Title: "Route not found", Message: "No route is registered for this hostname.", Hint: "wtree add " + host})
	})
	return handler
}

func serveNativeRelay(listener net.Listener, certFile, keyFile, registryFile string) error {
	return serveNativeRelayReady(listener, certFile, keyFile, registryFile, func() {})
}

func serveNativeRelayReady(listener net.Listener, certFile, keyFile, registryFile string, ready func()) error {
	pair, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return err
	}
	if err := privateRelayDir(filepath.Dir(registryFile)); err != nil {
		return err
	}
	socketPath := relaySocketPath(registryFile)
	if info, err := os.Lstat(socketPath); err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return fmt.Errorf("relay control path %s is not a socket", socketPath)
		}
		if conn, err := net.DialTimeout("unix", socketPath, time.Second); err == nil {
			conn.Close()
			return errors.New("relay control socket is already in use")
		}
		if err := os.Remove(socketPath); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	control, err := net.Listen("unix", socketPath)
	if err != nil {
		return fmt.Errorf("listen on relay control socket: %w", err)
	}
	defer control.Close()
	if err := os.Chmod(socketPath, 0600); err != nil {
		return err
	}
	stop := make(chan struct{}, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /info", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(relayInfo{Registry: registryFile, Cert: certFile, Key: keyFile, Address: listener.Addr().String()})
	})
	mux.HandleFunc("POST /stop", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		select {
		case stop <- struct{}{}:
		default:
		}
	})
	controlServer := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	defer controlServer.Close()
	go controlServer.Serve(control)
	server := &http.Server{Handler: relayHandler(registryFile), ReadHeaderTimeout: 10 * time.Second, TLSConfig: &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12}}
	done := make(chan error, 1)
	go func() { done <- server.ServeTLS(listener, "", "") }()
	ready()
	select {
	case <-stop:
		err := server.Close()
		_ = listener.Close()
		return err
	case err := <-done:
		return err
	}
}
