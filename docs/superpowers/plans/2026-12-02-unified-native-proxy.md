# Unified Native Proxy Implementation Plan

**Goal:** Use the built-in HTTPS relay on Linux and macOS without requiring Caddy, Podman, Docker, or a host-wide port policy change.

**Architecture:** Keep the existing atomically updated route registry and TLS paths. A single per-user relay binds only loopback port 443, drops privileges, and reads committed routes. Its lifecycle must identify and control only the matching relay, detect conflicts rather than stopping unrelated listeners, and let users remove routes even when the relay is down.

**Tech stack:** Go, Unix-domain process control, existing route registry and certificate provisioning.

## Tasks

1. Add native relay lifecycle tests for first-use provisioning, readiness, duplicate starts, failure, stop and port conflicts. Ensure tests do not bind production port 443 or require sudo.
2. Implement cross-platform startup and safe stop, retaining the existing attached sudo authorization and privilege-drop sequence. Verify the listener corresponds to this registry and certificate, and do not trust a PID alone. Preserve existing routes and certificate files.
3. Route Linux and macOS CLI operations through the same relay. Ensure `up` can bootstrap a fresh installation, `down` works offline, status preserves origin checks, and machine start/stop have consistent behavior. Do not change global Linux sysctls.
4. Exercise HTTPS forwarding, multiple dynamically changed routes, unknown hosts, request headers, WebSockets, inaccessible/malformed registries and listener isolation using disposable local fixtures. Test startup conflicts and concurrently invoked lifecycle operations.
5. Retire obsolete container code and tests where compatible with pre-existing local changes. Document how to stop an existing `wtree-caddy` manually before migration; do not touch it automatically. Explain certificate trust and renewal accurately.
6. Run `go test ./...`, `go test -race ./...`, `go vet ./...` and Linux/macOS cross-builds. Report what cannot be verified without a real macOS host or privileged interactive authorization.
