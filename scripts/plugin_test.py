#!/usr/bin/env python3
"""Runs every hook of the plugin the way Claude Code does, against the downloads
in dist/. Usage: scripts/plugin_test.py <version>"""
import functools, http.server, json, os, pathlib, shutil, subprocess, sys, tempfile, threading

version = sys.argv[1]
sys.stdout.reconfigure(encoding="utf-8")  # Windows has another default
repo = pathlib.Path(__file__).resolve().parent.parent
work = pathlib.Path(tempfile.mkdtemp())
root, data = work / "the plugin", work / "its data"
for d in (".claude-plugin", "hooks", "skills"):
    shutil.copytree(repo / d, root / d)
(root / "saerok.version").write_text(version + "\n")


# The launcher only knows GitHub; send it to dist/ instead.
class Quiet(http.server.SimpleHTTPRequestHandler):
    def log_message(self, *args):
        pass


web = http.server.ThreadingHTTPServer(("127.0.0.1", 0), functools.partial(Quiet, directory=str(repo / "dist")))
threading.Thread(target=web.serve_forever, daemon=True).start()
launcher = root / "hooks" / "saerok-launch"
text = launcher.read_text(encoding="utf-8")
real = "https://github.com/$repo/releases/download/$pin"
assert text.count(real) == 1
address = "http://127.0.0.1:%d" % web.server_port


def point(to):
    launcher.write_bytes(text.replace(real, to).encode())  # no line endings of Windows
    launcher.chmod(0o755)


hooks = json.loads((root / "hooks/hooks.json").read_text(encoding="utf-8"))["hooks"]
project = work / "project"
subprocess.run(["git", "init", "-q", str(project)], check=True)
subprocess.run(["git", "-C", str(project), "remote", "add", "origin", "https://github.com/acme/web.git"], check=True)


def fire(event, **more):
    [group] = hooks[event]
    [hook] = group["hooks"]
    fill = lambda s: s.replace("${CLAUDE_PLUGIN_ROOT}", str(root).replace("\\", "/"))
    env = {k: v for k, v in os.environ.items() if not k.startswith("SAEROK_")}
    env["CLAUDE_PLUGIN_DATA"] = str(data)
    # The launcher falls back to a saerok on PATH, which a developer has.
    env["PATH"] = os.pathsep.join(d for d in env["PATH"].split(os.pathsep) if not shutil.which("saerok", path=d))
    given = {"hook_event_name": event, "cwd": str(project), "session_id": "ci-" + work.name, **more}
    run = subprocess.run([fill(hook["command"])] + [fill(a) for a in hook["args"]], input=json.dumps(given).encode(),
                         capture_output=True, env=env, cwd=project, timeout=120)
    out, err = run.stdout.decode("utf-8"), run.stderr.decode("utf-8", "replace")
    print(event, more, "->", run.returncode, out[:90], err.strip()[:200])
    assert run.returncode == 0
    return out, err


point("http://127.0.0.1:1")
assert fire("UserPromptSubmit", prompt="wrap up") == ("", ""), "only the start of a session may install"
out, err = fire("SessionStart")
assert out == "" and "could not install" in err
point(address)
out, err = fire("SessionStart")
assert "acme/web/" in json.loads(out)["hookSpecificOutput"]["additionalContext"] and "installed" in err
point("http://127.0.0.1:1")  # from here on nothing may need the network
assert fire("SessionStart") == (out, "")
assert "wrap-up" in fire("UserPromptSubmit", prompt="오늘은 마무리하자")[0]
assert fire("UserPromptSubmit", prompt="read this file")[0] == ""
assert fire("Stop")[0] == ""

(root / "saerok.version").write_text("v0.0.1\n")
out, err = fire("SessionStart")
assert "acme/web/" in out and "could not install" in err, "a failed upgrade must keep the old program"
stamp = data / "bin" / "installed-version"
for have, pin, keep in (("v0.10.0", "v0.9.9", True), ("v1.0.0", "v0.99.9", True), ("v0.9.9", "v0.10.0", False)):
    stamp.write_bytes(have.encode() + b"\n")  # as the launcher writes it, also on Windows
    (root / "saerok.version").write_text(pin + "\n")
    out, err = fire("SessionStart")
    assert "acme/web/" in out and (err == "") == keep, "a resumed session's old pin must not replace a later program"
shutil.rmtree(data)
(root / "saerok.version").write_text(version + "\n")
sums = repo / "dist" / "SHA256SUMS"
kept = sums.read_bytes()
sums.write_bytes(b"".join(b"0" * 64 + l[64:] for l in kept.splitlines(True)))
try:
    point(address)
    out, err = fire("SessionStart")
    assert out == "" and "checksum mismatch" in err
finally:
    sums.write_bytes(kept)
print("ok")
