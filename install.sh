#!/usr/bin/env sh
# Saerok installer for macOS and Linux. Run it again to upgrade.
#
#   curl -fsSL https://raw.githubusercontent.com/poorants/saerok/main/install.sh | sh
#
# Settings, as environment variables of the sh that runs it:
#   SAEROK_VERSION       a specific release, as in v0.1.0 (default: the latest)
#   SAEROK_INSTALL_DIR   where to put the program (default: ~/.local/bin)
#   SAEROK_DOWNLOAD_URL  another place to download from; needs SAEROK_VERSION
set -eu

# Everything is in a function, so a download cut short runs nothing.
main() {
  releases="https://github.com/poorants/saerok/releases"
  dir="${SAEROK_INSTALL_DIR:-$HOME/.local/bin}"
  version="${SAEROK_VERSION:-}"

  for t in curl tar mktemp; do
    command -v "$t" >/dev/null 2>&1 || die "$t is needed and was not found"
  done
  case "$(uname -s)" in
    Linux) os=linux ;;
    Darwin) os=darwin ;;
    MINGW* | MSYS* | CYGWIN*) die "on Windows, use install.ps1 in PowerShell; see the README" ;;
    *) die "there is no download for $(uname -s)" ;;
  esac
  case "$(uname -m)" in
    x86_64 | amd64) arch=amd64 ;;
    arm64 | aarch64) arch=arm64 ;;
    *) die "there is no download for $(uname -m)" ;;
  esac
  [ "$os/$arch" != darwin/amd64 ] || die "there is no download for Intel Macs; build it with Go, see the README"

  if [ -z "$version" ]; then
    # The redirect names the latest tag. The API would do too, but it limits
    # anonymous callers by address, which a shared office soon runs into.
    version=$(curl -fsSLI -o /dev/null -w '%{url_effective}' "$releases/latest" | sed -n 's|.*/tag/||p')
    [ -n "$version" ] || die "no release was found at $releases"
  fi
  bin="$dir/saerok"
  if [ -x "$bin" ] && [ "$("$bin" version 2>/dev/null || true)" = "saerok $version" ]; then
    echo "saerok $version is already installed: $bin"
    return
  fi

  file="saerok_${version}_${os}_${arch}.tar.gz"
  from="${SAEROK_DOWNLOAD_URL:-$releases/download/$version}"
  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' EXIT
  trap 'exit 1' HUP INT TERM
  curl -fsSL -o "$tmp/$file" "$from/$file" || die "could not download $from/$file"
  curl -fsSL -o "$tmp/SHA256SUMS" "$from/SHA256SUMS" || die "could not download $from/SHA256SUMS"
  want=$(awk -v f="$file" '$2 == f { print $1 }' "$tmp/SHA256SUMS")
  if command -v sha256sum >/dev/null 2>&1; then
    got=$(sha256sum "$tmp/$file")
  else
    got=$(shasum -a 256 "$tmp/$file")
  fi
  [ -n "$want" ] && [ "$want" = "${got%% *}" ] || die "the checksum of $file is wrong; nothing was installed"
  tar -xzf "$tmp/$file" -C "$tmp" saerok

  # Swap by rename: a running copy keeps its old file.
  mkdir -p "$dir"
  mv "$tmp/saerok" "$bin.new"
  chmod 755 "$bin.new"
  mv "$bin.new" "$bin"
  "$bin" version >/dev/null || die "$bin was installed but does not run"
  echo "Installed saerok $version: $bin"
  echo
  echo "To connect Claude Code:"
  echo
  echo "  claude mcp add --scope user saerok -- \"$bin\" mcp"
  case ":$PATH:" in
    *":$dir:"*) ;;
    *) echo && echo "To run saerok in a terminal too, add $dir to your PATH." ;;
  esac
}

die() {
  echo "saerok install: $1" >&2
  exit 1
}

main
