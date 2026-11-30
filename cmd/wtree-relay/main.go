package main

import (
	"crypto/tls"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/darianbr/worktree/internal/wtree"
)

func main() {
	uidText := flag.String("uid", "", "invoking user UID")
	gidText := flag.String("gid", "", "invoking user GID")
	cert := flag.String("cert", "", "TLS certificate")
	key := flag.String("key", "", "TLS private key")
	registry := flag.String("registry", "", "route registry")
	flag.Parse()

	uid, err := strconv.Atoi(*uidText)
	if err != nil || *gidText == "" || *cert == "" || *key == "" || *registry == "" {
		fmt.Fprintln(os.Stderr, "wtree-relay: uid, gid, cert, key, and registry are required")
		os.Exit(2)
	}
	gid, err := strconv.Atoi(*gidText)
	if err != nil {
		fmt.Fprintln(os.Stderr, "wtree-relay: invalid gid")
		os.Exit(2)
	}

	handler := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		host := strings.TrimSuffix(req.Host, ".wtree.dev")
		if colon := strings.IndexByte(host, ':'); colon >= 0 {
			host = host[:colon]
		}
		data, err := os.ReadFile(*registry)
		if err != nil {
			http.Error(w, "route registry unavailable", http.StatusServiceUnavailable)
			return
		}
		var file struct {
			Version int `json:"version"`
			Routes  []struct {
				Slug string `json:"slug"`
				Port uint16 `json:"port"`
			} `json:"routes"`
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

	hooks := wtree.ProductionRelayHelperHooks(func(socket wtree.RelaySocket) error {
		pair, err := tls.LoadX509KeyPair(*cert, *key)
		if err != nil {
			return err
		}
		server := &http.Server{Handler: handler, TLSConfig: &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12}}
		return server.ServeTLS(socketNetListener(socket), *cert, *key)
	})
	if err := wtree.RunRelayHelper(uid, gid, hooks); err != nil {
		fmt.Fprintln(os.Stderr, "wtree-relay:", err)
		os.Exit(1)
	}
}

// socketNetListener adapts the relay socket interface to net.Listener.
func socketNetListener(socket wtree.RelaySocket) net.Listener {
	listener, ok := socket.(net.Listener)
	if !ok {
		panic("relay socket does not implement net.Listener")
	}
	return listener
}
