package wtree

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/gofrs/flock"
)

// relayInfo identifies the configuration used by a running relay. The control
// socket is accessible only through the user's private configuration directory.
type relayInfo struct {
	Registry string `json:"registry"`
	Cert     string `json:"cert"`
	Key      string `json:"key"`
	Address  string `json:"address"`
}

func relaySocketPath(registry string) string {
	return filepath.Join(filepath.Dir(registry), "relay.sock")
}

func privateRelayDir(dir string) error {
	if len(relaySocketPath(filepath.Join(dir, "routes.json"))) >= 104 {
		return fmt.Errorf("relay control socket path in %s is too long; set WTREE_CONFIG_DIR to a shorter private directory", dir)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return fmt.Errorf("relay configuration directory %s must be a private directory (mode 0700)", dir)
	}
	return nil
}

func relayRequest(ctx context.Context, socket, method, path string, result interface{}) error {
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 2 * time.Second}
	req, err := http.NewRequestWithContext(ctx, method, "http://relay"+path, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("relay control returned %s", resp.Status)
	}
	if result != nil {
		return json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(result)
	}
	return nil
}

func probeNativeRelay(ctx context.Context, p Paths, address string) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var info relayInfo
	if err := relayRequest(ctx, relaySocketPath(p.Registry), http.MethodGet, "/info", &info); err != nil {
		return fmt.Errorf("HTTPS relay control unavailable: %w", err)
	}
	if info != (relayInfo{Registry: p.Registry, Cert: p.Cert, Key: p.Key, Address: address}) {
		return errors.New("HTTPS relay is running with a different configuration; stop it before changing TLS or registry paths")
	}
	pair, err := tls.LoadX509KeyPair(p.Cert, p.Key)
	if err != nil {
		return fmt.Errorf("load relay certificate: %w", err)
	}
	// Verify the exact configured certificate, independent of OS trust. Browser
	// trust remains the user's responsibility and is not changed by this probe.
	dialer := tls.Dialer{NetDialer: &net.Dialer{Timeout: 2 * time.Second}, Config: &tls.Config{
		ServerName: "probe.wtree.dev", MinVersion: tls.VersionTLS12, InsecureSkipVerify: true,
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 || !bytes.Equal(cs.PeerCertificates[0].Raw, pair.Certificate[0]) {
				return errors.New("served certificate differs from configured certificate; restart relay")
			}
			cert := cs.PeerCertificates[0]
			if err := cert.VerifyHostname("probe.wtree.dev"); err != nil {
				return err
			}
			if now := time.Now(); now.Before(cert.NotBefore) || now.After(cert.NotAfter) {
				return errors.New("served certificate is not currently valid")
			}
			return nil
		},
	}}
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return fmt.Errorf("probe HTTPS relay: %w", err)
	}
	return conn.Close()
}

// withRelayLock serializes starts and stops across separate wtree processes.
func withRelayLock(ctx context.Context, p Paths, fn func() error) error {
	if err := privateRelayDir(filepath.Dir(p.Registry)); err != nil {
		return err
	}
	lock := flock.New(filepath.Join(filepath.Dir(p.Registry), "relay.lock"))
	lockCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ok, err := lock.TryLockContext(lockCtx, 50*time.Millisecond)
	if err != nil {
		return fmt.Errorf("acquire relay lock: %w", err)
	}
	if !ok {
		return errors.New("acquire relay lock: timed out")
	}
	defer lock.Unlock()
	return fn()
}

// The startup lock and one-use ticket close the gap between sudo -b returning
// and the helper actually binding. Stop revokes the ticket under the same lock.
// Never remove the lock file: replacing its inode would break serialization.
func acquireRelayStartupLock(ctx context.Context, registry string) (func(), error) {
	lock := flock.New(filepath.Join(filepath.Dir(registry), "relay-start.lock"))
	lockCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ok, err := lock.TryLockContext(lockCtx, 20*time.Millisecond)
	if err != nil {
		return nil, fmt.Errorf("acquire relay startup lock: %w", err)
	}
	if !ok {
		return nil, errors.New("acquire relay startup lock: timed out")
	}
	var once sync.Once
	return func() { once.Do(func() { _ = lock.Unlock() }) }, nil
}

func withRelayStartupLock(ctx context.Context, registry string, fn func() error) error {
	unlock, err := acquireRelayStartupLock(ctx, registry)
	if err != nil {
		return err
	}
	defer unlock()
	return fn()
}

// The helper holds the startup lock until control is available, so a stop
// either revokes an unclaimed ticket or waits and stops the running helper.
func runRelayWithTicket(registry, ticket string, run func(ready func()) error) error {
	unlock, err := acquireRelayStartupLock(context.Background(), registry)
	if err != nil {
		return err
	}
	defer unlock()
	stored, err := os.ReadFile(relayTicketPath(registry))
	if err != nil || ticket == "" || string(stored) != ticket {
		return errors.New("relay startup ticket is missing or revoked")
	}
	if err := revokeRelayTicket(registry); err != nil {
		return fmt.Errorf("consume relay startup ticket: %w", err)
	}
	return run(unlock)
}

func relayTicketPath(registry string) string {
	return filepath.Join(filepath.Dir(registry), "relay-start.ticket")
}

func revokeRelayTicket(registry string) error {
	err := os.Remove(relayTicketPath(registry))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func newRelayTicket(ctx context.Context, registry string) (string, error) {
	var token [32]byte
	if _, err := rand.Read(token[:]); err != nil {
		return "", err
	}
	ticket := hex.EncodeToString(token[:])
	err := withRelayStartupLock(ctx, registry, func() error {
		return os.WriteFile(relayTicketPath(registry), []byte(ticket), 0600)
	})
	return ticket, err
}

func newNativeRelayManager(p Paths, address string, launch func(context.Context, string) error, hints io.Writer) *RelayManager {
	probe := func(ctx context.Context) error { return probeNativeRelay(ctx, p, address) }
	stopLocked := func(ctx context.Context) error { return stopNativeRelay(ctx, p, address) }
	ensureLocked := func(ctx context.Context) error {
		if err := probe(ctx); err == nil {
			return nil
		}
		// Never start over a running instance, even if its TLS/config differs.
		var existing relayInfo
		if err := relayRequest(ctx, relaySocketPath(p.Registry), http.MethodGet, "/info", &existing); err == nil {
			return errors.New("HTTPS relay is already running with a different or stale configuration; run `wtree stop` before starting it again")
		}
		if conn, err := net.DialTimeout("tcp", address, 300*time.Millisecond); err == nil {
			conn.Close()
			return fmt.Errorf("%s is already in use; stop the existing listener (for a previous installation, inspect and stop wtree-caddy manually)", address)
		}
		if _, err := ProvisionTLS(p, hints); err != nil {
			return fmt.Errorf("provision TLS: %w", err)
		}
		if err := validateCertificate(p); err != nil {
			return err
		}
		ticket, err := newRelayTicket(ctx, p.Registry)
		if err != nil {
			return fmt.Errorf("create relay startup ticket: %w", err)
		}
		cleanup := func(startErr error) error {
			// Cleanup must continue even if the caller's context was canceled.
			cleanupCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := stopLocked(cleanupCtx); err != nil {
				return errors.Join(startErr, fmt.Errorf("revoke failed relay startup: %w", err))
			}
			return startErr
		}
		if err := launch(ctx, ticket); err != nil {
			return cleanup(err)
		}
		deadline := time.NewTimer(5 * time.Second)
		defer deadline.Stop()
		ticker := time.NewTicker(50 * time.Millisecond)
		defer ticker.Stop()
		var last error
		for {
			if last = probe(ctx); last == nil {
				return nil
			}
			select {
			case <-ctx.Done():
				return cleanup(ctx.Err())
			case <-deadline.C:
				return cleanup(fmt.Errorf("HTTPS relay did not become ready (check port %s and helper errors): %w", address, last))
			case <-ticker.C:
			}
		}
	}
	return &RelayManager{
		Probe: probe,
		Ensure: func(ctx context.Context) error {
			return withRelayLock(ctx, p, func() error { return ensureLocked(ctx) })
		},
		WithReady: func(ctx context.Context, apply func() error) error {
			return withRelayLock(ctx, p, func() error {
				if err := ensureLocked(ctx); err != nil {
					return err
				}
				return apply()
			})
		},
		Stop: func(ctx context.Context) error {
			return withRelayLock(ctx, p, func() error { return stopLocked(ctx) })
		},
	}
}

func stopNativeRelay(ctx context.Context, p Paths, address string) error {
	if err := withRelayStartupLock(ctx, p.Registry, func() error { return revokeRelayTicket(p.Registry) }); err != nil {
		return fmt.Errorf("revoke relay startup: %w", err)
	}
	var info relayInfo
	if err := relayRequest(ctx, relaySocketPath(p.Registry), http.MethodGet, "/info", &info); err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, net.ErrClosed) || errors.Is(err, syscall.ECONNREFUSED) {
			conn, dialErr := net.DialTimeout("tcp", address, 300*time.Millisecond)
			if dialErr == nil {
				conn.Close()
				return fmt.Errorf("relay control is unavailable but %s is still occupied; inspect the listener manually", address)
			}
			if !errors.Is(dialErr, syscall.ECONNREFUSED) {
				return fmt.Errorf("inspect relay listener: %w", dialErr)
			}
			return nil
		}
		return fmt.Errorf("inspect relay before stop: %w", err)
	}
	// Allow stopping the same registry's relay after cert/key paths change.
	if info.Registry != p.Registry || info.Address != address {
		return errors.New("refusing to stop a relay belonging to another configuration")
	}
	if err := relayRequest(ctx, relaySocketPath(p.Registry), http.MethodPost, "/stop", nil); err != nil {
		return fmt.Errorf("stop relay: %w", err)
	}
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := relayRequest(ctx, relaySocketPath(p.Registry), http.MethodGet, "/info", nil); err != nil {
			if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, net.ErrClosed) && !errors.Is(err, syscall.ECONNREFUSED) && !errors.Is(err, syscall.ECONNRESET) && !errors.Is(err, syscall.EPIPE) && !errors.Is(err, io.EOF) {
				return fmt.Errorf("inspect relay after stop: %w", err)
			}
			conn, dialErr := net.DialTimeout("tcp", address, 300*time.Millisecond)
			if dialErr == nil {
				conn.Close()
			} else if errors.Is(dialErr, syscall.ECONNREFUSED) {
				return nil
			} else {
				return fmt.Errorf("inspect relay listener after stop: %w", dialErr)
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return errors.New("relay did not stop")
		case <-ticker.C:
		}
	}
}
