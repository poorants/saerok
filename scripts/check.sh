#!/usr/bin/env sh
# Everything CI checks, on this computer. CI has no Mac, so run this on one
# before a release; elsewhere it finds a failure before a push does.
#   scripts/check.sh
set -eu
cd "$(dirname "$0")/.."
unformatted=$(gofmt -l .)
test -z "$unformatted" || { echo "gofmt: $unformatted" >&2; exit 1; }
go vet ./...
go test -race ./...
sh scripts/dist.sh v0.0.0-ci
sh scripts/install_test.sh v0.0.0-ci
python3 scripts/plugin_test.py v0.0.0-ci
echo "All checks passed."
