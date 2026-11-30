# macOS Relay and Sudo Authentication Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- `) syntax for tracking.

**Goal:** Make the macOS HTTPS relay authenticate interactively or through askpass, launch it with a detached privileged helper, and surface launch failures without masking them behind readiness timeouts.

**Architecture:** Add an abstract relay manager beside the existing container lifecycle. The authorization phase runs an attached `sudo -A -v` (or terminal-native sudo) until credentials are established; the launch phase uses `sudo -n` only after authorization and detaches the helper only after it has started. Platform-specific process launch remains isolated behind interfaces for testability.

**Tech Stack:** Go, macOS `sudo`, Podman/Docker host networking, HTTPS loopback relay process.

**Spec:** https://github.com/darianbr/worktree/issues/6

## Global Constraints

- Support terminal-based sudo authentication when a TTY is available and retain askpass support for non-interactive sessions.
- Keep sudo authorization live until the relay helper is launched; detach only after authorization/startup.
- Privileged helper binds port 443, then drops to invoking UID/GID before serving relay traffic.
- The main wtree process and Podman must remain unprivileged.
- Surface sudo launch errors directly rather than as relay readiness timeouts.
- Focused tests must never invoke real sudo or bind port 443.
- macOS implementation must fail closed unless loopback isolation and Podman flow are verified.

## Review Focus

- No TTY: askpass must be used when `SUDO_ASKPASS` is configured and no password prompt should depend on detached stdin. Test argument/environment construction.
- TTY: attached terminal prompts must use the process stdin/stdout/stderr and must not set detached session attributes. Test launch ordering and I/O forwarding.
- Authorization loss: launch must occur while credentials remain valid and must not detach before authorization succeeds. Test authorization-before-launch sequencing.
- Launch failure: a failed detached process must return its captured launch error, not a readiness timeout. Test error propagation.
- Privilege drop: helper must set user/group credentials after binding and before accepting traffic. Test UID/GID transition boundaries with platform-neutral hooks.
- Readiness: readiness probing must be bounded and distinguish timeout from launch failure. Test deadline and launch-error precedence.

---

### Task 1: Add Relay Authorization Abstraction

**Files:**
- Modify: `internal/wtree/threshold.go`
- Create: `internal/wtree/relay.go`
- Test: `internal/wtree/relay_test.go`

**Interfaces:**
- Produces: `SudoAuthorization` interface or function with `Authorize(context.Context) error`.
- Produces: `AuthorizeSudo(ctx, platform, stdin, stdout, stderr) error` for production use.

- [ ] **Step 1: Write failing tests for attached authorization arguments and askpass fallback.**

Test `TestSudoAuthorizationUsesAttachedTerminal` expects `sudo -A -v` (or platform-supported equivalent) with stdin/stdout/stderr attached and no `Setsid`/detached process mode.

Test `TestSudoAuthorizationUsesAskpassWithoutTTY` expects `sudo -A -v` with `SUDO_ASKPASS` preserved and no terminal prompt dependency.

- [ ] **Step 2: Run the focused test and verify it fails because relay authorization types do not exist.**

Run: `go test ./internal/wtree -run 'TestSudoAuthorization' -count=1`
Expected: compile failure naming missing relay authorization types.

- [ ] **Step 3: Implement the smallest authorization abstraction and production runner.**

Attach stdin/stdout/stderr for TTY sessions. Use `SUDO_ASKPASS` for non-TTY sessions when configured. Return wrapped sudo exit errors without launching any relay helper.

- [ ] **Step 4: Run focused tests and verify pass.**

Run: `go test ./internal/wtree -run 'TestSudoAuthorization' -count=1`
Expected: PASS.

### Task 2: Add Detached Relay Launch with Launch Error Propagation

**Files:**
- Create: `internal/wtree/relay.go`
- Test: `internal/wtree/relay_test.go`

**Interfaces:**
- Produces: `RelayLaunchError` containing command exit or process-start details.
- Produces: `LaunchRelay(ctx, helperPath, config) error` via injected process runner.

- [ ] **Step 1: Write failing tests for ordering and error precedence.**

Test authorization is successful before launch. Test launch failure is returned instead of a readiness timeout. Test detach/session attributes are set only after authorization and startup handoff.

- [ ] **Step 2: Run focused tests and verify RED.**

Run: `go test ./internal/wtree -run 'TestRelay' -count=1`
Expected: missing relay launch implementation.

- [ ] **Step 3: Implement launch behind an injectable command/process interface.**

Authorization and launch must be separate operations. The launch runner starts `sudo -n <helper>` with detach only for the helper process. Capture launch/startup errors and wrap them as `authorize/launch relay` failures.

- [ ] **Step 4: Run focused tests and verify pass.**

Run: `go test ./internal/wtree -run 'TestRelay' -count=1`
Expected: PASS.

### Task 3: Add Privileged Helper and UID/GID Drop Boundary

**Files:**
- Create: `cmd/wtree-relay/main.go`
- Create: `internal/wtree/relay_helper.go`
- Test: `internal/wtree/relay_test.go`

**Interfaces:**
- Produces: helper subcommand that binds loopback HTTPS relay socket before privilege drop.
- Produces: platform-neutral hooks for bind and credential drop.

- [ ] **Step 1: Write failing tests for bind-before-drop and no-privilege-renegotiation.**

Test the helper invokes bind at 127.0.0.1:443 before the UID/GID drop hook, then starts serving only after drop succeeds.

- [ ] **Step 2: Run focused tests and verify RED.**

Run: `go test ./internal/wtree -run 'TestRelayHelper|TestRelayPrivilege' -count=1`
Expected: missing helper boundary types.

- [ ] **Step 3: Implement helper lifecycle with injected bind/drop hooks.**

Bind loopback first, switch to invoking UID/GID, then serve using supplied routes and TLS. Keep Podman and main wtree process unprivileged.

- [ ] **Step 4: Run focused tests and verify pass.**

Run: `go test ./internal/wtree -run 'TestRelayHelper|TestRelayPrivilege' -count=1`
Expected: PASS.

### Task 4: Integrate Relay Ensure with macOS Engine Selection

**Files:**
- Modify: `internal/wtree/engine.go`
- Modify: `internal/wtree/app.go`
- Modify: `internal/wtree/cli.go`
- Test: `internal/wtree/engine_test.go`
- Test: `internal/wtree/cli_test.go`

- [ ] **Step 1: Write failing tests replacing the macOS fail-closed engine test with relay-manager injection.**

Test macOS selection obtains a relay-aware lifecycle only when Podman/Docker loopback prerequisites pass. Test ordinary terminal `proxy ensure` calls authorization and launch through the relay manager.

- [ ] **Step 2: Run focused tests and verify RED.**

Run: `go test ./internal/wtree -run 'Test.*(Mac|Relay|Proxy)' -count=1`
Expected: existing macOS fail-closed behavior conflicts with new relay expectations.

- [ ] **Step 3: Integrate relay ensure while preserving Linux container behavior.**

Add relay dependencies to `Dependencies` and route macOS reconciliation through them. Linux threshold/container behavior must remain unchanged.

- [ ] **Step 4: Run focused tests and verify pass.**

Run: `go test ./internal/wtree -run 'Test.*(Mac|Relay|Proxy)' -count=1`
Expected: PASS.

### Task 5: Full Verification and macOS Operator Notes

**Files:**
- Modify: `README.md`
- Modify: `docs/...` only if needed

- [ ] **Step 1: Run the complete Go test suite and vet.**

Run: `go test ./... && go vet ./...`
Expected: both succeed with no real sudo or 443 binding.

- [ ] **Step 2: Run platform-neutral regression tests with the race detector if supported.**

Run: `go test -race ./internal/wtree`
Expected: PASS.

- [ ] **Step 3: Document macOS verification boundaries and unprivileged flow.**

State that real Mac/Podman verification is not reproducible on this Linux host and list the exact manual commands/checks required before claiming macOS support.

- [ ] **Step 4: Review diff and commit.**

Run: `git diff --stat && git diff --check && git --no-pager diff`
Expected: focused diff, no whitespace errors.

---
