# macOS Native Relay Route Lifecycle — Design

**Status:** Approved
**Date:** 2026-11-30

## Intent

Enable `wtree up`, `down`, and `status` on macOS without routing worktree traffic
through Docker or Podman. The macOS relay already binds `127.0.0.1:443`, drops
to the invoking UID/GID, reads the route registry, and proxies to each
worktree's loopback port. This design makes that relay the macOS route path;
Linux keeps its existing Caddy-container path.

## Goals

- Allow concurrent macOS worktree routes through the native HTTPS relay.
- Keep the listener and upstream access loopback-only; do not rely on
  container-VM networking.
- Use the existing atomic route registry as the single source of truth.
- Keep `wtree proxy ensure` as the explicit relay-start prerequisite; normal
  route commands must not silently request sudo.
- Make route status reflect relay availability. `up` must fail clearly if the
  relay is unavailable; `down` must still be able to remove a route.
- Preserve Linux behavior and existing registry uniqueness/locking semantics.

## Non-goals

- Changing Linux Docker/Podman behavior, port setup, TLS provisioning, DNS, or
  the DMS UI workflow.
- Supporting macOS Caddy-container routing or proving Podman Machine/Docker
  Desktop host-network behavior.
- Claiming LAN isolation from DNS configuration alone.

## Approaches

1. **Native relay lifecycle on macOS — selected.** Route commands use the
   existing relay and registry directly and skip Caddy/container
   reconciliation. It matches the helper's existing routing implementation
   and the observed loopback-only listener.
2. **Keep Caddy in the macOS route path.** Forward the relay to a local Caddy
   port and retain container-managed routes. This preserves more shared
   behavior, but adds a hop and depends on unvalidated container networking.

## Constraints and calls

- Linux's current container lifecycle remains unchanged.
- The macOS relay remains an explicit prerequisite started by `wtree proxy
  ensure`; `up` checks readiness instead of escalating privileges.
- Route writes/removals remain serialized and atomic. The relay reads the
  committed registry, so no Caddyfile generation/reload is needed on macOS.
- `status` probes the relay without creating a route. `down` can clean up the
  registry even if the relay is stopped.
- Unit tests use injected platform/readiness dependencies and never bind port
  443 or invoke real sudo. Manual validation uses the unprivileged CLI with a
  loopback test server.

## Validation evidence and boundary

On 2026-11-30, `wtree proxy ensure` was run without `sudo go run`. The helper
ran as UID 501/GID 20, and `lsof` showed only `127.0.0.1:443`. A request to
`https://pr7-test.wtree.dev/` completed TLS verification and returned the
expected 404 for an unregistered route. Connecting to the Mac's LAN address
`192.168.87.36:443` was refused. A connection attempt from a second LAN device
has not been performed.

## Open to the builder

Choose the smallest platform-specific integration that keeps Linux untouched,
ensures readiness and stale-state reporting are testable, and leaves the
existing relay route lookup/registry protocol unchanged.
