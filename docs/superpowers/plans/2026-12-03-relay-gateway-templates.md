# Relay Gateway Templates Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Replace default wtree relay 404/502/503 bodies with embedded, minimal HTML templates that share common styles and offer a plain-language recovery hint.

**Architecture:** Add an embedded `gateway` package beneath `internal/wtree` with one renderer, a shared stylesheet, and separate 404/502/503 templates. The relay handler passes only a status, title, message, and hint into the renderer; no filesystem reads or technical error details reach browser content.

**Tech Stack:** Go standard library, `embed`, `html/template`, `net/http`, existing relay integration tests.

**Spec:** Approved design in the 2026-12-03 conversation: static templates in a folder, common styles, minimal pages, and command hints for recovery.

## Global Constraints

- Templates must be embedded in the binary; the relay must not read templates from runtime paths.
- Pages must remain minimal and non-technical; do not render Go errors, registry paths, ports, headers, or private key details.
- Preserve HTTP status codes: 404 for missing or invalid routes, 502 for an unavailable upstream, 503 for an unavailable route registry.
- Normal routed upstream responses must remain byte-for-byte unchanged.
- No release tag or GitHub release is created for this feature.

## Review Focus

- Missing route: 404 HTML named `404.html`, with a route-registration hint if a slug is known.
- Stopped upstream: 502 HTML, with a hint to start the upstream server on the displayed port.
- Registry unavailable or malformed: 503 HTML, with `wtree status` guidance and no technical exception text.
- Host/port escaping: dynamic host and hint values must be HTML-escaped.
- Browser/runtime behavior: CSS is embedded, and `Cache-Control: no-store` remains set.

## File Structure

- Create `internal/wtree/gateway/styles.css`: shared visual styles for all gateway pages.
- Create `internal/wtree/gateway/404.html`: missing, invalid, or unregistered route template.
- Create `internal/wtree/gateway/502.html`: upstream unavailable template.
- Create `internal/wtree/gateway/503.html`: registry/gateway unavailable template.
- Create `internal/wtree/gateway/gateway.go`: embedded filesystem and renderer for `GatewayPage(w, status, data)`.
- Modify `internal/wtree/relay_helper.go`: route gateway branches through the embedded renderer.
- Modify `internal/wtree/native_relay_integration_test.go`: assert status, template copy, hint, and normal route behavior.

---

### Task 1: Add Gateway Template Package

**Files:**
- Create: `internal/wtree/gateway/gateway.go`
- Create: `internal/wtree/gateway/styles.css`
- Create: `internal/wtree/gateway/404.html`
- Create: `internal/wtree/gateway/502.html`
- Create: `internal/wtree/gateway/503.html`
- Test: `internal/wtree/native_relay_integration_test.go`

**Interfaces:**
- Consumes: `net/http`, embedded template filenames, gateway page data.
- Produces: `func Render(w http.ResponseWriter, status int, data Page) error` and `type Page struct { Status, Title, Message, Hint string }`.

- [ ] **Step 1: Write the failing tests**

Add tests to `native_relay_integration_test.go` that assert:
- unknown routes return 404 and contain `Route not found` plus `wtree add` guidance;
- stopped upstreams return 502 and contain `Upstream unavailable` plus the route's upstream port in a hint such as `start the server on port 3001`;
- registry read or JSON failures return 503 and contain `Gateway unavailable` plus `wtree status`.
- dynamic values are HTML-escaped rather than interpreted.

- [ ] **Step 2: Run the integration test and verify it fails**

Run: `GOPROXY=direct go test -count=1 ./internal/wtree -run TestNativeRelayLifecycleAndHTTPSRoutes`
Expected: FAIL because template files/renderer do not exist or because plain responses remain.

- [ ] **Step 3: Create template assets and renderer**

Create all five gateway files. Use `embed.FS` for `*.html` and `styles.css`; parse only named templates into one template set; render the selected page with `html/template` to prevent HTML injection.

Each template must include:
- document title
- status code
- title
- message
- hint
- shared stylesheet link/inline import mechanism that works without runtime filesystem access

Use a stable minimalist design: restrained color, centered narrow content, clear status label, and optional hint command in a small code-like panel.

- [ ] **Step 4: Replace inline relay HTML**

Modify `relayHelper.go` to call `gateway.Render` instead of `relayGatewayPage`, preserving `Content-Type` and `Cache-Control: no-store`.

Map branches to pages:
- invalid/non-wtree host and missing route: 404
- stopped upstream: 502 with the route port hint
- missing/corrupt/unreadable registry: 503 with `wtree status` hint

- [ ] **Step 5: Run focused integration test**

Run: `GOPROXY=direct go test -count=1 ./internal/wtree -run TestNativeRelayLifecycleAndHTTPSRoutes`
Expected: PASS with custom 404/502/503 bodies and unchanged successful upstream body.

- [ ] **Step 6: Run full verification**

Run:
- `GOPROXY=direct go test -count=1 -timeout=90s ./...`
- `GOPROXY=direct go test -race -count=1 -timeout=120s ./...`
- `GOPROXY=direct go vet ./...`
Expected: all pass.

- [ ] **Step 7: Commit and stop**

Commit the gateway template feature on the current branch. Do not create a tag or GitHub release for this change.
