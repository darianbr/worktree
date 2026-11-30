# macOS Native Relay Route Lifecycle Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Enable macOS worktree route commands through the existing loopback HTTPS relay without using Docker or Podman for route activation.

**Architecture:** Keep `SelectEngine` fail-closed on Darwin, but route macOS lifecycle operations through the existing relay and atomic route registry. The relay's TLS listener is probed on loopback; Linux continues to use its existing Caddy-container reconciliation and route activation.

**Tech Stack:** Go, standard-library `crypto/tls` and `net`, existing route registry and test fakes.

**Spec:** `docs/superpowers/specs/2026-11-30-macos-native-relay-design.md`

## Global Constraints

- Linux's current container lifecycle remains unchanged.
- The macOS relay remains an explicit prerequisite started by `wtree proxy ensure`; `up` checks readiness instead of escalating privileges.
- Route writes/removals remain serialized and atomic. The relay reads the committed registry, so no Caddyfile generation/reload is needed on macOS.
- `status` probes the relay without creating a route. `down` can clean up the registry even if the relay is stopped.
- Unit tests use injected platform/readiness dependencies and never bind port 443 or invoke real sudo.

## Review Focus

- A Darwin `up` must fail with an actionable `wtree proxy ensure` hint when the relay is unavailable; test probe failure before registry mutation.
- Darwin route activation must not discover, start, reload, or stop a container; assert the injected engine is never called.
- Darwin `down` must remove a route when the relay is unavailable; assert registry cleanup and no engine/probe dependency.
- A Darwin `status` with routes must report a stale relay when the TLS probe fails; assert its status and operator hint.
- Linux route activation and reconciliation must remain container-backed; retain and run existing Linux lifecycle tests.

---

### Task 1: Add Platform-Aware Relay Readiness

**Files:**
- Modify: `internal/wtree/app.go`
- Modify: `internal/wtree/relay.go`
- Modify: `internal/wtree/cli.go`
- Test: `internal/wtree/relay_test.go`
- Test: `internal/wtree/cli_test.go`

**Interfaces:**
- Produces: `Dependencies.Platform string`, set to `runtime.GOOS` by `DefaultDependencies`.
- Produces: `RelayManager.Probe func(context.Context) error`.
- Produces: `ProbeRelay(ctx context.Context) error`, which performs a bounded TLS probe to `127.0.0.1:443` using server name `probe.wtree.dev`.

- [ ] **Step 1: Write a failing test for a verified relay TLS handshake.**

Add `TestProbeRelayCompletesVerifiedTLSHandshake` against a test TLS listener on an ephemeral loopback port. Use a certificate trusted by a test root pool for `probe.wtree.dev`; also assert that a closed endpoint returns an error. The test must not bind port 443.

- [ ] **Step 2: Run the focused test and verify it fails for the missing probe.**

Run: `go test ./internal/wtree -run '^TestProbeRelayCompletesVerifiedTLSHandshake$' -count=1`
Expected: FAIL because the `probeRelayAt` test seam and `ProbeRelay` are not implemented.

- [ ] **Step 3: Implement the bounded probe and wire it into default relay dependencies.**

Add `probeRelayAt(ctx context.Context, address, serverName string, roots *x509.CertPool) error` and `ProbeRelay(ctx context.Context) error` in `internal/wtree/relay.go`. `ProbeRelay` uses `127.0.0.1:443`, `probe.wtree.dev`, TLS 1.2+, and system roots; `probeRelayAt` allows the test to use an ephemeral port and test root. Assign `ProbeRelay` to `RelayManager.Probe` and set `Dependencies.Platform` in `DefaultDependencies`. Keep relay startup authorization and launch behavior unchanged.

- [ ] **Step 4: Run focused relay tests and verify they pass.**

Run: `go test ./internal/wtree -run 'TestProbeRelay|TestProxyEnsure' -count=1`
Expected: PASS without binding port 443 or invoking real sudo.

### Task 2: Route macOS Lifecycle Through the Registry

**Files:**
- Modify: `internal/wtree/app.go`
- Modify: `internal/wtree/reconcile.go`
- Modify: `internal/wtree/cli.go`
- Test: `internal/wtree/app_test.go`
- Test: `internal/wtree/reconcile_test.go`
- Test: `internal/wtree/cli_test.go`

**Interfaces:**
- Consumes: `Dependencies.Platform`, `RelayManager.Probe`, and `ProbeRelay` from Task 1.
- Produces: macOS `Reconcile` readiness from the relay probe; route mutations that commit only through `Registry.transaction`.
- Preserves: Darwin `SelectEngine` fail-closed behavior, Linux `LifecycleEngine` behavior, and the existing registry schema.

- [ ] **Step 1: Write failing tests for Darwin reconciliation, route activation, and cleanup.**

Add tests that verify:
- `TestReconcileDarwinUsesRelayWithoutEngine` returns `ProxyServing` when the injected probe succeeds and never calls `Engine`.
- `TestUpFailsWhenDarwinRelayUnavailable` reports the `wtree proxy ensure` hint and does not add a route when the probe fails.
- `TestDownRemovesDarwinRouteWhenRelayUnavailable` removes the route without probing or calling `Engine`.
- `TestStatusReportsDarwinRelayUnavailable` labels existing routes stale and prints the relay hint after a probe failure.

- [ ] **Step 2: Run the focused tests and verify the expected failures.**

Run: `go test ./internal/wtree -run 'Test(ReconcileDarwin|UpFailsWhenDarwin|DownRemovesDarwin|StatusReportsDarwin|ActivateDarwin)' -count=1`
Expected: FAIL because Darwin still uses container reconciliation and blocks route activation.

- [ ] **Step 3: Add the macOS lifecycle branch without changing Linux behavior.**

In `Reconcile`, use the relay probe for Darwin and do not call the engine. In `activate`, make Darwin route updates a no-op outside the registry transaction. In `Run`, let Darwin `down` skip relay reconciliation so it can clean stale routes; keep `up` readiness-gated and `status` probe-backed. Add the `wtree proxy ensure` hint for relay failures. Leave `SelectEngine`'s Darwin rejection intact.

- [ ] **Step 4: Run the focused route lifecycle tests and verify they pass.**

Run: `go test ./internal/wtree -run 'Test(ReconcileDarwin|UpFailsWhenDarwin|DownRemovesDarwin|StatusReportsDarwin|ActivateDarwin)' -count=1`
Expected: PASS; injected engines are not called for Darwin cases.

### Task 3: Document and Verify the macOS Workflow

**Files:**
- Modify: `README.md`
- Modify: `docs/superpowers/specs/2026-11-30-macos-native-relay-design.md`

**Interfaces:**
- Consumes: completed macOS relay lifecycle from Tasks 1–2.
- Produces: operator instructions that distinguish the macOS relay path from Linux Caddy-container routing.

- [ ] **Step 1: Update the README and mark the approved design.**

Document `wtree proxy ensure` as a normal-user command (never `sudo go run`), explain that macOS routes use the native loopback relay while Linux uses Caddy in a container, and retain the boundary that no second-device LAN test has been performed. Change the design status from draft to approved.

- [ ] **Step 2: Run Go tests, vet, race tests, and whitespace validation.**

Run:

```sh
go test ./...
go vet ./...
go test -race ./internal/wtree
git diff --check
```

Expected: all Go checks pass and `git diff --check` reports no errors.

- [ ] **Step 3: Verify the live macOS worktree route end-to-end.**

Run the normal-user CLI (not `sudo go run`): ensure the relay, start `wtree-test-server` on port 3001, register a route such as `pr7-test`, and verify `https://pr7-test.wtree.dev/` returns the test-server response with TLS verification enabled. Confirm `lsof` shows only `127.0.0.1:443`, the LAN-address connection is refused, `wtree status` reports serving, and `wtree down --slug pr7-test` removes the route.
