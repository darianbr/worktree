# wtree Makefile Test Server Example

This example shows a minimal upstream test server with Make targets that use
the canonical `darianbr/makefiles` `wtree` module.

## Quick start

Run the example route commands as your normal user. Do not prefix `make`
commands with `sudo`; `wtree` requests elevation internally when needed.

1. Start the upstream server:

```sh
make server
```

If you want a quick target overview without module dispatch output, run:

```sh
make example-help
```

2. In another terminal, register a route:

```sh
make route-up
```

`route-up` automatically generates local test TLS files in `.certs/` when they
do not exist, and passes them to the `wtree` module as `WTREE_CERT_FILE` and
`WTREE_KEY_FILE`.

On Linux with rootless Podman, the example also preflights
`net.ipv4.ip_unprivileged_port_start` and stops early with the exact one-time
sysctl fix command when low ports are blocked.

3. Check routing status:

```sh
make route-status
```

4. Remove the route when finished:

```sh
make route-down
```

If the slug is already active, `route-up` prints targeted remediation steps:
remove the existing route (`make route-down WTREE_SLUG=<slug>`) or choose a new
slug (`make route-up WTREE_SLUG=<new-slug>`).

## Variables

- `WTREE_PORT` (default `3001`): local upstream port.
- `WTREE_SLUG` (default `wtree-example`): route slug for `*.wtree.dev`.
- `SERVER_NAME` (default `example`): response instance name.
- `WTREE_CERT_DIR` (default `./.certs`): local cert/key output directory.
- `WTREE_SELINUX_RELABEL` (default `1`): opt-in shared relabel for bind
  sources in this disposable example flow.

## Notes

- The first `make wtree ...` command auto-fetches the module into
  `.makefiles/modules/wtree/`.
- The example needs `openssl` to generate local test certs automatically.
- If you do not want SELinux relabel in this example, run with
  `WTREE_SELINUX_RELABEL=0`.
- Keep `.makefiles/` out of source control.