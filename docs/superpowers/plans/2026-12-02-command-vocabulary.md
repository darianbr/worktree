# Consistent wtree Commands Implementation Plan

**Goal:** Align the wtree CLI and canonical Make module on `add <port> [slug]`, `remove [slug]`, `start`, `stop`, and `status`, with no legacy aliases.

**Architecture:** Add/remove manage registry entries; start/stop manage the shared native relay. Status reports relay health and each route independently without starting services. The Make module forwards positional arguments safely through environment variables and only starts or stops the proxy for scoped calls, keeping project-owned aggregate start/stop recipes independent.

**Tech stack:** Go CLI and tests, GNU Make dispatcher and shell integration tests.

1. Update CLI argument parsing and diagnostics; retain the internal relay-helper entry point only as a hidden implementation detail.
2. Implement read-only combined proxy and per-route status, including empty registries, stopped relays and mixed upstream health; test exit status and no implicit starts.
3. Update the canonical Make module registration, recipes and positional dispatch. Verify scoped commands, variable inputs, safe handling of hostile values, rejected retired names, and project-owned start/stop composition.
4. Update both repositories' current README and examples, preserving historical plans as history. Test the Go suite, race tests, vet, cross-builds, Make module and dispatcher tests and an offline real-binary integration fixture.
