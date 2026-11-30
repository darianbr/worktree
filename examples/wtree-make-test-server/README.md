# wtree Makefile Test Server Example

This example shows a minimal upstream test server with Make targets that use
the canonical `darianbr/makefiles` `wtree` module.

## Quick start

1. Start the upstream server:

```sh
make server
```

2. In another terminal, register a route:

```sh
make route-up
```

3. Check routing status:

```sh
make route-status
```

4. Remove the route when finished:

```sh
make route-down
```

## Variables

- `WTREE_PORT` (default `3001`): local upstream port.
- `WTREE_SLUG` (default `wtree-example`): route slug for `*.wtree.dev`.
- `SERVER_NAME` (default `example`): response instance name.

## Notes

- The first `make wtree ...` command auto-fetches the module into
  `.makefiles/modules/wtree/`.
- Keep `.makefiles/` out of source control.