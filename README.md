# wtree

`wtree` maps Git worktree names to local HTTPS URLs such as
`https://jira-12345.wtree.dev`, forwarding each request to a development
server on the same host. The intended DNS record for `*.wtree.dev` resolves to
`127.0.0.1`; configure equivalent local resolution if needed. Windows is not
supported in v1.

The current native relay works on Linux and macOS and does not use Caddy,
Docker, Podman, or a container. Existing binaries from older releases may use
the previous Caddy/container implementation; use a release containing the
native relay before relying on these instructions.

## Requirements and relay

The CLI and release builds target Linux and macOS on amd64 and arm64. An
end-user installation needs a matching release binary, not a Go toolchain.
Building from source requires Go 1.26 or newer. The Make module can lazily
provision a versioned binary into `.makefiles/tools/`.

The runtime uses one shared native HTTPS relay for the user's routes
on both Linux and macOS. It listens only on `127.0.0.1:443` and forwards to
loopback development servers. It requires no Caddy, Docker, Podman, container
image, or host-wide sysctl change. Port 443 must be available.

`wtree add` starts or checks the relay automatically; `wtree start` also starts
or checks it. Run them as the normal user. The
relay uses sudo authorization for the
privileged port-443 bind; the helper drops to the invoking user's UID/GID
before serving requests. Do not run the whole CLI or `go run` with sudo. The
relay is shared and persists after the last route is removed, until
`wtree stop` or the process or host stops. Starting it again makes the
persisted routes available again.

### Validation status

A macOS smoke test on 2026-12-03 exercised the native relay on loopback port
443 with a real matching leaf/key pair, route registration, upstream requests,
TLS serving, relay stop, route removal, and cleanup. It did not test a second
LAN device or macOS migration. Automated integration tests also exercise the
relay on high loopback ports with TLS, multiple routes, WebSocket upgrades, and
custom gateway pages. A Linux port-443 smoke test additionally verified TLS
routes, unknown-host handling, the relay identity, and shutdown.

## Local TLS

The runtime provisions a local CA and a wildcard certificate for
`*.wtree.dev` when needed, without an external certificate distribution
channel. An existing valid certificate and key can be used instead. The default
files are under the user's configuration directory:

| Platform | Configuration directory |
|----------|-------------------------|
| Linux and macOS | `${XDG_CONFIG_HOME:-$HOME/.config}/wtree` |

`XDG_CONFIG_HOME`, when set, must be absolute. Without it, `HOME` must be
absolute. Earlier macOS releases used `$HOME/Library/Application Support/wtree`;
see the migration procedure below before switching.

The certificate and key default to `tls/fullchain.pem` and `tls/privkey.pem`
under that directory. The local CA certificate and private key are
`tls/ca.pem` and `tls/ca.key`. `WTREE_CONFIG_DIR` overrides the configuration
directory, including the route registry and default TLS paths;
`WTREE_CERT_FILE` and `WTREE_KEY_FILE` independently override the leaf
certificate and key paths. Use the same configuration and TLS paths for all
commands sharing a relay. Explicitly configured TLS files must already contain a
valid pair; wtree will not generate or overwrite them if they are invalid or
missing. The configuration directory must be private (mode
0700); if its Unix control socket path is too long, choose a shorter private
directory with `WTREE_CONFIG_DIR`.

When a local CA is created, wtree prints a trust hint. **Creating the CA does
not itself make it trusted.** Install `tls/ca.pem` in the appropriate system
and/or browser trust store using your platform's procedures; Linux trust-store
commands vary by distribution, and some browsers use a separate store. Verify
TLS with the intended client. Only trust a CA you control: protect `ca.key` and
`privkey.pem`, keep them out of Git and release artifacts, and never distribute
the CA private key. An externally supplied certificate must also be trusted by
the intended clients; validating a certificate/key pair is not the same as
verifying client trust.

After replacing or rotating TLS files, restart the relay with
`wtree stop` followed by `wtree start` and verify the served
certificate. Do not assume a running relay reloads changed files automatically.
Stopping the relay does not remove the persisted route registry.

To install a user-provided certificate and key, place the pair in the default
TLS directory and keep the private key private:

```sh
mkdir -p "$HOME/.config/wtree/tls"
cp "$HOME/Downloads/domain.cert.pem" "$HOME/.config/wtree/tls/fullchain.pem"
cp "$HOME/Downloads/private.key.pem" "$HOME/.config/wtree/tls/privkey.pem"
chmod 0600 "$HOME/.config/wtree/tls/fullchain.pem" "$HOME/.config/wtree/tls/privkey.pem"
wtree stop
wtree start
```

Verify that the leaf certificate includes `*.wtree.dev` and `wtree.dev`, and
that it matches the private key. You can also use absolute custom paths with
`WTREE_CERT_FILE` and `WTREE_KEY_FILE`, but use the same overrides for every
command sharing the relay. The certificate and key pair must be complete;
wtree refuses to generate or overwrite invalid custom TLS material.

## Route lifecycle

Start the development server separately and bind it to `127.0.0.1`; wtree
neither starts nor supervises it. From the Git worktree containing the server,
run:

```sh
wtree add 3000
wtree status
wtree remove
```

`add` prints the URL and requires a port from 1 to 65535; it does not check that
the upstream is listening. A ticket in the branch name takes precedence, so
`feat/JIRA-12345-this-is-a-new-feature` becomes `jira-12345`. Otherwise the
branch is normalized and truncated to a DNS label. Use `wtree add 3000 my-branch` to
override it, including on detached HEAD or outside Git. Explicit slugs are lowercased and must
be valid DNS labels of at most 63 characters. Each active slug is unique, even
for repeated `add` calls from the same worktree; run `remove` first or choose
another slug.

Git discovery is optional when an explicit slug is supplied. If the command is
run outside a Git worktree, the route still uses the current directory as its
worktree path. Slugless `add` and `remove` require Git to derive a branch name or
find routes belonging to the current worktree.

`status` does not change routes or start the proxy: it reports the proxy first,
then each registered route and its upstream TCP health. It may create the
configuration directory and registry lock file if absent. It returns nonzero
if routes exist but the proxy or any upstream is unavailable. An empty registry
returns zero even if the proxy is down.

`remove` with a slug removes that route directly and does not require Git.
Without a slug, `remove` removes the current worktree's route; if it owns several routes, use
`wtree remove my-branch`. An absent route is safe to remove again, and route
cleanup works while the relay is stopped. If the server exits separately, the
route remains until `remove` and requests can fail with an upstream error.
Stopping the relay leaves routes registered; start it again to serve them.
Removing the last route does not stop the relay. There is no wtree
authentication or browser-origin filtering; applications remain responsible for
their own protections.

### Gateway pages

The relay uses small HTML gateway pages instead of raw HTTP error text:

- `404` for unknown, malformed, removed, or unregistered routes
- `502` for an active route whose upstream server is not responding
- `503` for an unavailable or unreadable route registry

A 502 page reports the route's upstream port and tells the user to start the
server on that port. A 503 page suggests `wtree status` for diagnosis. A page
does not expose registry paths, private keys, or internal error text.

## Troubleshooting

**Browser reports `ERR_TUNNEL_CONNECTION_FAILED` while curl works:**
VPNs and browser/VPN tunnels can reroute `*.wtree.dev` away from loopback.
Temporarily disable the tunnel, exclude `darian.wtree.dev` or `*.wtree.dev`
through your VPN split-tunnel settings, or verify that macOS DNS reaches loopback:

```sh
dscacheutil -q host -a name darian.wtree.dev
```

Then verify the relay directly:

```sh
curl --resolve darian.wtree.dev:443:127.0.0.1 https://darian.wtree.dev/
```

**The browser loads a directory listing:**
The relay is working and forwarding to the configured upstream. Check that the
upstream server is serving the application you expect on the route's port.
This is an upstream page, not a wtree gateway page.

**An upstream returns 502:**
Start the development server on the port shown by `wtree status`. The route
remains registered while the upstream is stopped.

**Port 443 is unavailable:**
Confirm the listener before changing anything:

```sh
lsof -nP -iTCP:443 -sTCP:LISTEN
wtree stop
```

Do not stop an unrelated listener. If wtree reports that port 443 is occupied,
resolve the owner first.

**No-cgo Darwin binaries fail migration safety checks:**
A Darwin binary built without cgo cannot assess descriptor-bound ACLs and
`migrate-config` fails closed. Normal status/start/stop commands are still
usable. Published release archives in this checkout are cross-built with
`CGO_ENABLED=0`; use a cgo-capable macOS build and verify ACL behavior on the real
destination filesystem before attempting migration.

**Certificate looks invalid or was regenerated unexpectedly:**
Stop the relay, back up `~/.config/wtree/tls`, and inspect `ca.pem`,
`ca.key`, `fullchain.pem`, and `privkey.pem`. Explicit `WTREE_CERT_FILE` and
`WTREE_KEY_FILE` files are never generated or overwritten by wtree. Restart
with `wtree stop && wtree start` after replacing or repairing files.

**A route is outside Git:**
Use an explicit slug with `wtree add <port> <slug>`. Slugless `add` derives a
Git branch slug. `wtree remove <slug>` removes an explicit slug without Git;
`wtree remove` without a slug needs Git to locate routes belonging to the
current worktree.

## Migrating an existing macOS configuration

macOS migration is available only with the safety checks needed for that
platform; no-cgo builds fail closed. Real macOS ACL and filesystem verification
are still required before using migration as a supported operator procedure.
Do not attempt migration against the user's real configuration until the
remaining safety/runtime checks listed in the migration handoff are complete.

Migration is explicit and does not start the proxy; wtree does not merge
configurations or replace an existing destination, even an empty directory. First stop the old
relay and all old wtree commands and helpers. For example, with the old binary
or a binary supporting `stop`, use the legacy directory explicitly:

```sh
WTREE_CONFIG_DIR="$HOME/Library/Application Support/wtree" wtree stop
```

Confirm that the old relay and its helpers are stopped and port 443 is free.
Migration checks the loopback port by attempting a local TCP connection; it
does not bind port 443. Do not terminate an unrelated listener. Older v0.2
helpers can start without honoring the newer locks: wtree cannot prove one
will not start later, so keep
all old binaries and helpers stopped during and after migration. Back up the
legacy directory privately, including its private keys, before proceeding.

With `WTREE_CONFIG_DIR`, `WTREE_CERT_FILE` and `WTREE_KEY_FILE` unset, run a
version of wtree that supports migration:

```sh
wtree migrate-config
```

If `XDG_CONFIG_HOME` is set, the destination is its `wtree` subdirectory;
otherwise it is `$HOME/.config/wtree`. The command retains the legacy files
as a backup and copies the persistent route and TLS state without regenerating
keys. After migration, verify the routes and TLS identity before starting the
relay. Use `WTREE_CONFIG_DIR` only when intentionally selecting a configuration;
it bypasses automatic legacy detection and is not accepted by migration.
Migration also refuses explicit TLS path overrides; review them separately.
Terminal, GUI and launchd processes must use the same `XDG_CONFIG_HOME` to
select the same configuration.

Migration assumes other processes running under your user account are trusted.
It cannot prevent a malicious same-user process from replacing lock files or
changing configuration while migration is running.

If the destination already exists, or the legacy data changes after migration,
wtree requires manual reconciliation instead of overwriting or merging either
copy. Stop all versions first, securely back up both directories, then decide
which state to retain; private key files and migration metadata are sensitive.
Returning to an older binary can change the legacy copy and cause the two
configurations to diverge. Do not remove a copy or marker until the desired
routes, certificates and trust are verified and the conflict is understood.

## Migration from the Linux Caddy container

Migration is manual; the native relay does not automatically stop or migrate
an old `wtree-caddy` container. Before switching, preserve the existing route
registry and TLS files, including private keys, in their configuration location
and make secure backups. Check the existing engine and container ownership
before taking action: another user's or project's container may use the same
name. For example, inspect `wtree-caddy` using the Docker or Podman context
that created it, check its labels, mounts and owner, and check both engines if
necessary. Do not remove its data, registry, or TLS files.

Once you have confirmed it is your old wtree container, stop it manually with
the existing engine, for example `podman stop wtree-caddy` or
`docker stop wtree-caddy`, as appropriate. Do not blindly stop both. Confirm
that `127.0.0.1:443` is free, start the native relay, then check the routes and
TLS with the intended client. If the old certificate is expired or invalid,
review and back up the TLS files before starting: local provisioning may issue
new certificate material. Do not assume an automatic migration or reload.

Older versions may have changed the host-wide Linux unprivileged-port threshold
and left a `port-threshold` marker in the configuration directory. The native
relay does not modify or restore that setting automatically. If this applies,
check the marker's recorded original value and the current host policy, then
consult your administrator before changing the sysctl or removing the marker.

## Developer-only sections

### Local build and checks

With Go 1.26 or newer:

```sh
git clone https://github.com/darianbr/worktree
cd worktree
go build -o wtree ./cmd/wtree
go test ./...
go vet ./...
```

To build a specific version, check out the corresponding tag or commit first.
These checks do not substitute for an end-to-end port-443 and TLS smoke test on
each target platform.

### Manual test upstreams

The repository includes a loopback-only HTTP server for exercising multiple
routes. Start instances in separate terminals:

```sh
go run ./cmd/wtree-test-server --port 3001 --name first
go run ./cmd/wtree-test-server --port 3002 --name second
```

Each response is JSON containing the instance name, request host and path.
Register routes from separate worktrees with the corresponding ports, then
request their HTTPS URLs with certificate verification enabled. Stop each
server with Ctrl-C and remove its route with `wtree remove`.

For local testing, `.certs/` is Git-ignored. If using a separate certificate
and key, set `WTREE_CERT_FILE` and `WTREE_KEY_FILE` to their absolute paths
before calling `wtree`; use the same paths for all routes sharing the relay.
Keep the directory and keys private and never commit them.

### Make integration

The repository root Makefile uses the canonical `darianbr/makefiles` wtree
module. Its project targets include:

```sh
make start                       # register the route and start the example server
make stop                        # remove the example route
make wtree add 3001 my-slug      # add a route without starting the server
make wtree remove my-slug        # remove a specific route
make wtree status                # proxy and route health
make wtree start                 # start/check the shared proxy
make wtree stop                  # stop the proxy; retain routes
```

This checkout builds its own CLI from source as `.makefiles/tools/wtree-dev`
for status and scoped lifecycle commands, unless `WTREE_BIN` is overridden.
The example server also uses `go run`, so this checkout's Make workflow requires
Go, even though the release binary itself does not.

For local development with a sibling `makefiles` checkout containing a newer
module, refresh the cache from that checkout:

```sh
MAKEFILES_BASE_URL="file://$(cd ../makefiles && pwd)/modules" bash ../makefiles/fetch wtree --force
```

This replaces cached shared-core and wtree module files, not routes, TLS files,
or the cached release binary. Repeat it after clearing `.makefiles/` when testing
module changes locally.

The wtree module is maintained in the canonical `darianbr/makefiles`
repository. Add this to a consumer's Makefile (recipe lines require tabs):

```make
-include .makefiles/modules/wtree/Makefile

.makefiles/modules/%/Makefile:
	curl -sf https://darianbr.github.io/makefiles/fetch | bash /dev/stdin $*
```

GNU Make remakes the missing include on first invocation, for example when
running `make wtree help`. Add `.makefiles/` to the consumer's Git ignore
list; it is a generated cache. See the canonical Makefiles documentation for
fetch and cache management.

`make wtree help`, `install`, `add`, `remove`, `start`, `stop`, `status`, and
`clean` are scoped module operations. For example, `make wtree add 3000`
registers a route and `make wtree remove` removes it. `WTREE_PORT` and
`WTREE_SLUG` can supply defaults; the slug overrides the branch-based
name; `WTREE_CERT_FILE` and `WTREE_KEY_FILE` can select TLS files. Scoped
`clean` leaves active routes, the proxy and the binary alone. The canonical
aggregate `make clean`, by contrast, removes the shared `.makefiles/` cache.
Projects remain responsible for starting and stopping their servers.

The canonical Makefiles module follows the latest published wtree release; it
does not expose a `WTREE_VERSION` pin. `WTREE_BIN` defaults to
`.makefiles/tools/wtree`, and `WTREE_LATEST_URL` resolves the latest release tag.
`install`, `add`, `remove`, `start`, `stop`, and `status` lazily download an
HTTPS archive and `SHA256SUMS` when the binary is absent or the latest tag
changes; the checksum is served by the same release host and is not an
independent signature. An existing non-symlink executable `WTREE_BIN` is reused
without download or re-verification. Help and scoped clean do not install the
binary. Use an accessible HTTPS release mirror via `WTREE_LATEST_URL` and
`WTREE_RELEASE_URL`, or supply a pre-provisioned binary with `WTREE_BIN`.
Module and dispatcher tests are maintained in the canonical Makefiles
repository, not this checkout.

## Release builds

Publish a matching release and its archives and `SHA256SUMS` at the configured
HTTPS release URL before relying on Makefiles latest-release download. The Make
module reads the latest GitHub release tag and downloads
`wtree_<version>_<os>_<arch>.tar.gz` plus `SHA256SUMS` from it. Supply an
existing non-symlink executable via `WTREE_BIN` when a release is not yet
appropriate. The Make module itself must also be published in its canonical
repository.

Pushing a `v*` tag triggers the release workflow. The Linux release builder
requires GNU tar, gzip, and `sha256sum`. To build and validate assets locally, run
`bash scripts/build-release.sh v<release-tag>`, for example
`bash scripts/build-release.sh v0.4.5`. This does not publish a release.
The build sets `main.version` to the tag without `v` and checks the native
Linux binary's `wtree version` output before packaging.

For a tag such as `v0.4.5`, the generated files in `dist/` are:

- `wtree_0.4.5_darwin_amd64.tar.gz`
- `wtree_0.4.5_darwin_arm64.tar.gz`
- `wtree_0.4.5_linux_amd64.tar.gz`
- `wtree_0.4.5_linux_arm64.tar.gz`
- `SHA256SUMS`

Each archive contains only the `wtree` executable. The checksum manifest
uses the standard `sha256sum` format and covers all four archives. Run
`bash scripts/check-release-assets.sh dist 0.4.5` to validate them, or run
the script without arguments for its offline self-test. No certificates,
keys, or DNS credentials are included in release archives.
