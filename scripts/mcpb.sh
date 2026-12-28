#!/usr/bin/env sh
# Makes the entries for the MCP Registry out of a finished release. There are two
# bundles (MCPB) with the same released programs in them, because an app can ask
# only for text or a yes, not for one of two ways: Saerok asks for the address of
# the server, and Saerok Local asks nothing. Each has an entry of its own, because
# the packages of one entry have no names to tell them apart.
# Run it after scripts/sign.sh. It uploads and publishes nothing; it prints the
# commands that do. The same release always gives the same bundles.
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
# Claude's app shows these before it installs. It leaves much space between the
# items of a list and puts the name of the site behind a link, so there is neither.
kinds = [{
    "name": "saerok",
    "title": "Saerok",
    "about": "One shared memory for all your coding agents, sessions and devices: a self-hosted knowledge base.",
    "long": """What one session learns, every other one finds, on all your devices. The documents are in one database on a server of your own.

**You need** a Saerok server on a device that stays on, and Tailscale on each device, which is also the sign-in. The documentation below shows how to set them up.

**After installing**, enter the address of your server, save, and switch the extension on.

**No server?** Install Saerok Local instead. It keeps the documents on this computer, and you can move them to a server later.""",
    "documentation": repo + "/blob/main/docs/tailscale.md",
    "args": ["mcp", "--server", "${user_config.server}"],
    "user_config": {
        "server": {
            "type": "string",
            "title": "Address of your Saerok server",
            "description": "The address that the server printed, such as http://home.tail1234.ts.net:7236/mcp",
            # Claude's app asks at the installation only for what is required.
            "required": True,
        },
    },
}, {
    "name": "saerok-local",
    "title": "Saerok Local",
    "about": "A shared memory for the coding agents on this computer: a knowledge base in one local database.",
    "long": """What one session learns, the next one finds. The documents are in one database on this computer. There is nothing to set up.

**More than one device?** Install Saerok instead. It shares one database between all of them, on a server of your own. You can begin here and move your documents there later.""",
    "documentation": repo + "#readme",
    "args": ["mcp"],
    "user_config": {},
}]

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
programs = [
    ("icon.png", 0o644, Path(".claude-plugin/icon.png").read_bytes()),
    ("LICENSE", 0o644, released(mac, "LICENSE")),
    ("THIRD_PARTY_NOTICES.txt", 0o644, released(mac, "THIRD_PARTY_NOTICES.txt")),
    ("server/saerok-linux", 0o755, linux),
    ("server/saerok-linux-amd64", 0o755, released(f"saerok_{version}_linux_amd64.tar.gz", "saerok")),
    ("server/saerok-linux-arm64", 0o755, released(f"saerok_{version}_linux_arm64.tar.gz", "saerok")),
    ("server/saerok-darwin", 0o755, released(mac, "saerok")),
    ("server/saerok.exe", 0o755, released(f"saerok_{version}_windows_amd64.zip", "saerok.exe")),
]
for kind in kinds:
    def run(name):
        return {"command": "${__dirname}/server/" + name, "args": kind["args"]}
    assert len(kind["about"]) <= 100, "the registry takes 100 characters"
    manifest = {
        "manifest_version": "0.3",
        "name": kind["name"],
        "display_name": kind["title"],
        "version": number,
        "description": kind["about"],
        "long_description": kind["long"],
        "author": {"name": "poorants", "url": "https://github.com/poorants"},
        "repository": {"type": "git", "url": repo + ".git"},
        "homepage": repo,
        "documentation": kind["documentation"],
        "support": repo + "/issues",
        "icon": "icon.png",
        "server": {
            "type": "binary",
            "entry_point": "server/saerok-linux",
            "mcp_config": {
                **run("saerok-linux"),
                "platform_overrides": {"darwin": run("saerok-darwin"), "win32": run("saerok.exe")},
            },
        },
        "user_config": kind["user_config"],
        "tools_generated": True,
        "keywords": ["knowledge-base", "memory", "markdown", "sqlite", "local-first"],
        "license": "MIT",
        "compatibility": {"platforms": ["darwin", "win32", "linux"]},
    }
    bundle = out / f"{kind['name']}-{number}.mcpb"
    with zipfile.ZipFile(bundle, "w", zipfile.ZIP_DEFLATED, compresslevel=9) as z:
        for name, mode, data in [("manifest.json", 0o644, json.dumps(manifest, indent=2).encode()), *programs]:
            i = zipfile.ZipInfo(name)  # a fixed date, so the bundle comes out the same
            i.create_system, i.external_attr = 3, (0o100000 | mode) << 16
            i.compress_type = zipfile.ZIP_DEFLATED
            z.writestr(i, data)

    server = {
        "$schema": "https://static.modelcontextprotocol.io/schemas/2025-12-11/server.schema.json",
        "name": "io.github.poorants/" + kind["name"],
        "title": kind["title"],
        "description": kind["about"],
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
    (out / f"server-{kind['name']}.json").write_text(json.dumps(server, indent=2) + "\n")
PY
cat dist/server-saerok.json dist/server-saerok-local.json
cat <<END

To publish them, with https://github.com/modelcontextprotocol/registry installed:
  gh release upload $version -R poorants/saerok dist/saerok-${version#v}.mcpb dist/saerok-local-${version#v}.mcpb
  mcp-publisher login github
  mcp-publisher publish dist/server-saerok.json
  mcp-publisher publish dist/server-saerok-local.json
END
