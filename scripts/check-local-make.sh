#!/usr/bin/env bash
# Verify this checkout's Make integration uses the current CLI, not a release.
set -euo pipefail
repo=$(cd "$(dirname "$0")/.." && pwd)
config=$(mktemp -d)
trap 'rm -rf "$config"' EXIT
export WTREE_CONFIG_DIR="$config"
unset WTREE_BIN WTREE_VERSION WTREE_PORT WTREE_SLUG MAKEFLAGS GNUMAKEFLAGS MF_SCOPED_MODULE MF_LEGACY_GOALS
cd "$repo"
for args in 'status' 'wtree status'; do
  # These controlled words intentionally split into Make goals.
  output=$(make --no-print-directory $args)
  case "$output" in *'Proxy: down'*'No routes'*) ;; *)
    printf 'unexpected output for make %s: %s\n' "$args" "$output" >&2
    exit 1 ;;
  esac
done
help=$(make --no-print-directory wtree help)
case "$help" in *'Available targets: add clean help install remove start status stop'*) ;; *)
  printf 'stale wtree Make module: %s\n' "$help" >&2
  exit 1 ;;
esac
local_bin="$config/wtree-dev"
make --no-print-directory -j4 install WTREE_LOCAL_BIN="$local_bin" WTREE_BIN="$local_bin"
case "$("$local_bin" --help)" in *'add <port> [slug]'*) ;; *)
  printf '%s\n' 'aggregate install did not build the current CLI' >&2
  exit 1 ;;
esac
printf '%s\n' 'local Make integration passed'
