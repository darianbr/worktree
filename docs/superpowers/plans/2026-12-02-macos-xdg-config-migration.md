# macOS XDG Configuration Migration Implementation Plan

> **For Hermes:** Use subagent-driven-development to implement and review this plan task-by-task.

**Goal:** Use the same XDG-style configuration root on Linux and macOS while preserving existing macOS wtree routes and TLS identity.

**Architecture:** Keep `WTREE_CONFIG_DIR` as the highest-priority explicit override. Otherwise resolve `$XDG_CONFIG_HOME/wtree` when the variable is set to an absolute path, or `$HOME/.config/wtree` when it is unset. On macOS detect the old `$HOME/Library/Application Support/wtree` directory before initializing the new default, and provide an explicit, offline migration command that copies persistent state atomically rather than silently merging or deleting either directory. This plan assumes the desired new macOS location is XDG-compatible, not always the literal `~/.config/wtree` when `XDG_CONFIG_HOME` is set.

**Tech stack:** Go, `github.com/gofrs/flock`, existing native relay and registry, GNU Make integration, macOS and Linux GitHub Actions.

## Safety decisions and current behavior

- v0.3.0 `internal/wtree/paths.go:13` calls `os.UserConfigDir()`: macOS uses `$HOME/Library/Application Support/wtree`; Linux uses `${XDG_CONFIG_HOME:-$HOME/.config}/wtree`. On macOS Go ignores `XDG_CONFIG_HOME` for `UserConfigDir`. `WTREE_CONFIG_DIR` overrides both.
- Preserve Linux behavior: reject a relative `XDG_CONFIG_HOME`, as Go currently does on Unix; reject missing/invalid `HOME` when a home-derived path is required. Do not silently interpret a relative XDG path relative to the working directory.
- `WTREE_CONFIG_DIR` bypasses automatic legacy detection and migration. Explicit certificate/key overrides retain their current meaning and must not be copied, rewritten, or deleted as part of migration. Document that users must keep those files available.
- Detection and status must never migrate automatically or start/stop a relay. Do not create the destination first when legacy state needs migration; `DefaultDependencies` currently calls `OpenRegistry`, which eagerly creates the directory, and `main` builds dependencies before command dispatch. Restructure initialization so the migration decision and command happen before any destination initialization, including the hidden helper path.
- If only the legacy directory has persistent state, report its path and instructions to stop the old relay and run `wtree migrate-config`. Keep other operations from creating or changing the new registry until the user decides. Allow an explicit `WTREE_CONFIG_DIR` to continue operating the old location, including `WTREE_CONFIG_DIR="$HOME/Library/Application Support/wtree" wtree stop`.
- If the destination already has meaningful state and legacy state also exists, fail closed with both paths and recovery guidance; do not merge registries or overwrite files. A previously completed migration must be distinguishable from independent divergent state. Empty directories or lock files alone are not proof of meaningful state, but an existing destination, even empty, must not be overwritten during migration; require manual resolution.
- Neither same-host locking nor a migration marker can prevent an older binary from recreating or changing legacy state after the migration lock is released. v0.2.0 also has an unguarded helper that can bind late without a ticket. Require users to stop all old binaries and helpers and avoid running them after migration; retain the source's persistent data as a backup and document that rollback requires reconciling changes rather than blindly copying stale state back. Creating missing legacy lock files may change directory metadata; never unlink or replace those locks.

## Task 1: Resolve paths consistently

**Files:** `internal/wtree/paths.go`, `internal/wtree/paths_test.go`.

1. Extract a pure path resolver accepting OS, home, `XDG_CONFIG_HOME`, `WTREE_CONFIG_DIR`, `WTREE_CERT_FILE`, and `WTREE_KEY_FILE`; use `os.UserHomeDir` / environment only at the outer boundary. Include a separate resolver for the historical macOS default independent of the current XDG environment.
2. Add table-driven tests for Linux and macOS: unset XDG, absolute XDG, relative XDG, explicit `WTREE_CONFIG_DIR`, missing home, custom TLS overrides, and paths with spaces. Verify explicit override precedence and that old macOS path detection does not change Linux behavior. Run `go test ./internal/wtree -run 'Test.*Paths' -count=1`; confirm the new cases fail before implementing.
3. Implement the resolver, rerun the tests, and cross-build the CLI for Linux/macOS amd64/arm64. Do not change the default on unsupported platforms without an explicit decision.

## Task 2: Specify and test migration discovery

**Files:** `internal/wtree/paths.go`, `internal/wtree/cli.go`, `cmd/wtree/main.go`, new `internal/wtree/config_migration_test.go`, relevant CLI tests.

1. Add tests for fresh install, legacy-only state, new-only state, both with state, an empty new directory, already-completed migration, corrupt legacy registry, symlinks, and an explicit override. Use only `t.TempDir` fixtures and inject OS/home values, so tests run on both Linux and macOS.
2. Ensure preflight occurs before `OpenRegistry` creates a destination. `version`, `--help`, and the hidden `relay-helper` must not trigger migration; the helper must continue to use its explicitly passed registry/certificate paths. Ensure `status` cannot silently copy or move files. Verify a legacy-path stop remains possible through the explicit override.
3. Implement a documented `wtree migrate-config` entry point for the old default to the new default; it must not start a relay or perform network access, and must refuse ambiguous simultaneous custom configuration. Update help and `internal/wtree/command_contract_test.go` for the public command. Add diagnostics that name the relevant paths without printing secret contents.

## Task 3: Migrate persistent state without loss

**Files:** new `internal/wtree/config_migration.go`, `internal/wtree/config_migration_test.go`, `internal/wtree/native_relay.go` only if a shared ownership-safe inspection helper is needed.

1. Write tests for preservation of `routes.json`, `tls/ca.pem`, `tls/ca.key`, `tls/fullchain.pem`, `tls/privkey.pem`, the trust-hint marker, legacy persistent metadata such as `Caddyfile` and `port-threshold`, and file modes. Compare bytes/fingerprints without logging private key contents. Confirm a trusted CA is not regenerated and routes are unchanged. Preserve the source directory as an untouched recovery copy.
2. Require the relay to be stopped using its legacy control socket; if control is ambiguous, a relevant lock cannot be obtained, or the listener is still occupied, fail with actionable instructions rather than stopping an unknown process. Under a fixed documented lock order, acquire the old lifecycle lock and old registry lock for the inspection and snapshot; account for the helper startup lock and in-flight starts before copying. Never replace lock inodes while another process could hold them. Hold locks through publication; explicitly document that this cannot control future old-version launches.
3. Create a private staging directory adjacent to the destination (same filesystem) and copy validated regular persistent files with restrictive modes. Do not migrate `relay.sock`, `relay.lock`, `relay-start.lock`, `relay-start.ticket`, `routes.json.lock`, or other runtime sockets/locks/tickets. Never follow symlinks or special files; refuse unexpected entries with a clear message rather than silently losing them. Validate the registry and certificate/key material without changing the existing CA identity; do not generate or overwrite custom TLS files. Clearly handle a legacy directory with no TLS material as an absent pair, not a reason to synthesize new identity during migration.
4. Flush copied files and staging metadata as appropriate; publish with platform-specific atomic no-overwrite directory rename (`unix.Renameat2` / `RENAME_NOREPLACE` on Linux, `unix.RenameatxNp` / `RENAME_EXCL` on macOS), never `os.Rename` over an existing destination or a non-atomic fallback. Store a private versioned manifest recording the original source path and inventory hashes; compare the source snapshot, not the legitimately changing destination, on subsequent checks. Treat private-key hashes as sensitive metadata. On interruption, preserve the legacy source and never expose a partial destination; test retry, injected read/write/permission failures, existing destination, and concurrent migrators. Do not delete arbitrary stale staging directories.
5. Test a running legacy relay and a delayed in-flight v0.3.0 start using high loopback ports or hook-based fixtures, not the user's real port 443. Assert migration never moves active runtime files and never reports success while a cooperating legacy start can still claim the snapshot. An unguarded v0.2.0 helper is not lock-protected and cannot be excluded automatically; document manual quiescence rather than promising otherwise.

## Task 4: Document and verify the full workflow

**Files:** `README.md`, `internal/wtree/command_contract_test.go`, `.github/workflows/test.yml` only if needed.

1. Document XDG path precedence, the existing macOS path, `WTREE_CONFIG_DIR` and TLS overrides, the explicit migration/stop flow, existing-target conflicts, preserved source, trust identity, mixed-version and rollback limitations. Explain that GUI/launchd and terminal environments must agree on `XDG_CONFIG_HOME`.
2. Run `go test -count=1 ./...`, `go test -race -count=1 ./...`, `go vet ./...`, and `git diff --check`. Run supported Linux/macOS amd64/arm64 cross-builds and verify actual macOS CI/runtime for path selection, locks, Unix socket behavior, and migration. Cross-compilation alone is not macOS runtime verification.
3. Run an isolated end-to-end migration with a populated legacy registry and CA, compare persistent content, restart an isolated relay against the new path, and verify routes and the same CA fingerprint. Include a real macOS privileged port-443 test only with a disposable config and explicit authorization; do not change system trust, touch the user's live proxy, or change sysctls.
4. If the CLI gains `migrate-config`, evaluate whether the canonical `darianbr/makefiles` module should expose `make wtree migrate-config`, update both repositories together if so, and release a compatible CLI before updating the module pin. Do not alter unrelated dirty work or commit/push without a separate request.
