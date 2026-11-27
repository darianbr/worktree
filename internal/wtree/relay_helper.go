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
	"strings"

	"golang.org/x/sys/unix"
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
			if err := unix.Setgroups([]int{}); err != nil {
				return err
			}
			if err := unix.Setgid(gid); err != nil {
				return err
			}
			if err := unix.Setuid(uid); err != nil {
				return err
			}
			return nil
		},
		Serve: serve,
	}
}

// RunRelayServer starts the macOS privileged relay helper. It is kept behind
// the hidden `proxy relay-helper` subcommand and is never started by the
// unprivileged main process directly.
func RunRelayServer(uid, gid int, certFile, keyFile, registryFile string) error {
	handler := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		host := req.Host
		if colon := strings.IndexByte(host, ':'); colon >= 0 {
			host = host[:colon]
		}
		host = strings.TrimSuffix(host, ".wtree.dev")
		data, err := os.ReadFile(registryFile)
		if err != nil {
			http.Error(w, "route registry unavailable", http.StatusServiceUnavailable)
			return
		}
		var file struct {
			Version int     `json:"version"`
			Routes  []Route `json:"routes"`
		}
		if err := json.Unmarshal(data, &file); err != nil || file.Version != 1 {
			http.Error(w, "route registry unavailable", http.StatusServiceUnavailable)
			return
		}
		for _, route := range file.Routes {
			if route.Slug == host {
				target, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", route.Port))
				httputil.NewSingleHostReverseProxy(target).ServeHTTP(w, req)
				return
			}
		}
		http.NotFound(w, req)
	})

	hooks := ProductionRelayHelperHooks(func(socket RelaySocket) error {
		pair, err := tls.LoadX509KeyPair(certFile, keyFile)
		if err != nil {
			return err
		}
		listener, ok := socket.(net.Listener)
		if !ok {
			return errors.New("relay socket does not implement net.Listener")
		}
		server := &http.Server{
			Handler: handler,
			TLSConfig: &tls.Config{
				Certificates: []tls.Certificate{pair},
				MinVersion:   tls.VersionTLS12,
			},
		}
		return server.ServeTLS(listener, certFile, keyFile)
	})
	return RunRelayHelper(uid, gid, hooks)
}
