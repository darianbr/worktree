package wtree

import (
	"errors"
	"fmt"
	"net"
	"syscall"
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
