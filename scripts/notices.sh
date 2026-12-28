#!/usr/bin/env sh
# Prints the licence of Go and of every module built into any of the downloads.
# Their terms ask for the text to travel with the program.
set -eu
cd "$(dirname "$0")/.."
echo "Saerok includes the following software."
show() {
  printf '\n%s\n%s\n\n' "================================================================" "$1"
  cat "$2"
}
license="$(go env GOROOT)/LICENSE"
[ -f "$license" ] || license="$(go env GOROOT)/../LICENSE" # Go from Homebrew
show "Go standard library: LICENSE" "$license"
for os in linux darwin windows; do
  CGO_ENABLED=0 GOOS=$os go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}} {{.Dir}}{{end}}{{end}}' ./cmd/saerok
done | sort -u | while read -r path version dir; do
  found=
  for f in "$dir"/LICEN* "$dir"/NOTICE* "$dir"/COPYING*; do
    [ -f "$f" ] || continue
    show "$path $version: $(basename "$f")" "$f"
    found=1
  done
  [ -n "$found" ] || { echo "no licence found for $path" >&2; exit 1; }
done
