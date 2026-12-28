#!/usr/bin/env sh
# Makes the entry for the MCP Registry out of a finished release: one bundle
# (MCPB) with the released programs in it, and the server.json that points to
# it. Run it after scripts/sign.sh. It uploads and publishes nothing; it prints
# the commands that do. The same release always gives the same bundle.
#   scripts/mcpb.sh v0.1.0
set -eu
version="${1:?usage: scripts/mcpb.sh <version>}"
cd "$(dirname "$0")/.."
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
# For a try before the release: SAEROK_DOWNLOAD_URL=file:///path/to/dist
base="${SAEROK_DOWNLOAD_URL:-https://github.com/poorants/saerok/releases/download/$version}"
for f in SHA256SUMS "saerok_${version}_darwin_arm64.tar.gz" "saerok_${version}_linux_amd64.tar.gz" \
  "saerok_${version}_linux_arm64.tar.gz" "saerok_${version}_windows_amd64.zip"; do
  curl -fsSL -o "$tmp/$f" "$base/$f"
done
mkdir -p dist
python3 - "$version" "$tmp" dist <<'PY'
import hashlib, json, sys, tarfile, zipfile
from pathlib import Path

version, got, out = sys.argv[1], Path(sys.argv[2]), Path(sys.argv[3])
number = version.removeprefix("v")
repo = "https://github.com/poorants/saerok"
about = "One shared memory for all your coding agents, sessions and devices: a self-hosted knowledge base."
guide = repo + "/blob/main/docs/tailscale.md"
# Claude's app puts much space between the items of a list, so there is none.
long = f"""What one session learns, every other one finds. Use it in one of two ways, set in the box **Your Saerok server** (later under Configure):

**With your server.** Every session on all your devices shares one database, on the device you choose. Needs [Tailscale]({guide}) on each device, which is also the sign-in. Best for more than one device, or for working with others. Enter the address of your server.

**On this computer only.** The sessions on this computer share one database here. Needs nothing else. Best for a single computer, or to try it first. Enter the word `local`.

You can [move to a server later]({guide}#from-one-computer-to-a-server) and take your documents along."""
assert len(about) <= 100, "the registry takes 100 characters"

sums = dict(reversed(line.split()) for line in (got / "SHA256SUMS").read_text().splitlines())
def released(name, member):
    data = (got / name).read_bytes()
    if hashlib.sha256(data).hexdigest() != sums[name]:
        sys.exit(name + " does not match SHA256SUMS")
    if name.endswith(".zip"):
        return zipfile.ZipFile(got / name).read(member)
    return tarfile.open(got / name).extractfile(member).read()

mac = f"saerok_{version}_darwin_arm64.tar.gz"
# A manifest tells systems apart but not processors, so Linux starts a script.
# Windows on ARM runs the amd64 program.
linux = b"""#!/bin/sh
case "$(uname -m)" in
  x86_64) arch=amd64 ;;
  aarch64 | arm64) arch=arm64 ;;
  *) echo "saerok has no program for $(uname -m)" >&2; exit 1 ;;
esac
exec "$(dirname "$0")/saerok-linux-$arch" "$@"
"""
def run(name):
    return {"command": "${__dirname}/server/" + name, "args": ["mcp"]}
manifest = {
    "manifest_version": "0.3",
    "name": "saerok",
    "display_name": "Saerok",
    "version": number,
    "description": about,
    "long_description": long,
    "author": {"name": "poorants", "url": "https://github.com/poorants"},
    "repository": {"type": "git", "url": repo + ".git"},
    "homepage": repo,
    "documentation": repo + "#readme",
    "support": repo + "/issues",
    "icon": "icon.png",
    "server": {
        "type": "binary",
        "entry_point": "server/saerok-linux",
        "mcp_config": {
            **run("saerok-linux"),
            "env": {"SAEROK_SERVER": "${user_config.server}"},
            "platform_overrides": {"darwin": run("saerok-darwin"), "win32": run("saerok.exe")},
        },
    },
    "user_config": {
        "server": {
            "type": "string",
            "title": "Your Saerok server",
            "description": "Enter its address, such as http://home.tail1234.ts.net:7236/mcp, to share one database between all your devices (needs Tailscale: " + guide + "). Or enter the word local to keep the documents on this computer only. On the server itself, enter local too.",
            # Without a value the app does not start the extension, so the choice
            # is made on purpose. A default would hide it.
            "required": True,
        },
    },
    "tools_generated": True,
    "keywords": ["knowledge-base", "memory", "markdown", "sqlite", "local-first"],
    "license": "MIT",
    "compatibility": {"platforms": ["darwin", "win32", "linux"]},
}
files = [
    ("manifest.json", 0o644, json.dumps(manifest, indent=2).encode()),
    ("icon.png", 0o644, Path(".claude-plugin/icon.png").read_bytes()),
    ("LICENSE", 0o644, released(mac, "LICENSE")),
    ("THIRD_PARTY_NOTICES.txt", 0o644, released(mac, "THIRD_PARTY_NOTICES.txt")),
    ("server/saerok-linux", 0o755, linux),
    ("server/saerok-linux-amd64", 0o755, released(f"saerok_{version}_linux_amd64.tar.gz", "saerok")),
    ("server/saerok-linux-arm64", 0o755, released(f"saerok_{version}_linux_arm64.tar.gz", "saerok")),
    ("server/saerok-darwin", 0o755, released(mac, "saerok")),
    ("server/saerok.exe", 0o755, released(f"saerok_{version}_windows_amd64.zip", "saerok.exe")),
]
bundle = out / f"saerok-{number}.mcpb"
with zipfile.ZipFile(bundle, "w", zipfile.ZIP_DEFLATED, compresslevel=9) as z:
    for name, mode, data in files:
        i = zipfile.ZipInfo(name)  # a fixed date, so the bundle comes out the same
        i.create_system, i.external_attr = 3, (0o100000 | mode) << 16
        i.compress_type = zipfile.ZIP_DEFLATED
        z.writestr(i, data)

server = {
    "$schema": "https://static.modelcontextprotocol.io/schemas/2025-12-11/server.schema.json",
    "name": "io.github.poorants/saerok",
    "title": "Saerok",
    "description": about,
    "version": number,
    "websiteUrl": repo + "#readme",
    "repository": {"url": repo, "source": "github"},
    "packages": [{
        "registryType": "mcpb",
        "identifier": f"{repo}/releases/download/{version}/{bundle.name}",
        "version": number,
        "fileSha256": hashlib.sha256(bundle.read_bytes()).hexdigest(),
        "transport": {"type": "stdio"},
    }],
}
(out / "server.json").write_text(json.dumps(server, indent=2) + "\n")
PY
cat dist/server.json
cat <<END

To publish it, with https://github.com/modelcontextprotocol/registry installed:
  gh release upload $version -R poorants/saerok dist/saerok-${version#v}.mcpb
  mcp-publisher login github
  mcp-publisher publish dist/server.json
END
