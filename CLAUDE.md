# CLAUDE.md

- Build and test: `CGO_ENABLED=0 go build ./cmd/saerok`, `go vet ./...`, `go test ./...`. The program must stay one static binary, so no cgo.
- `internal/text` holds everything that decides ranking terms and knows nothing about storage. A second database backend must reuse it.
- `docs`, `revisions`, `aliases`, `members`, `votes`, `owners` and `images` hold what exists nowhere else: never drop or rewrite them in a migration. The rest of the database is derived.
- The store has one connection. Read all rows (`collect`) before the next query, or it deadlocks.
- A ranking change needs `TestSearchQuality` numbers from before and after in the pull request (`go test ./internal/store -run Quality -v`).
- Schema changes are appended to `migrations`; one that has been released is never edited.
- The size and quality in `internal/store/images.go` were measured: fresh Claude sessions read made-up screens at each size and were scored against what is on them. At 768 pixels layout and colours are right and nearly all text is; at 640 small text goes, at 512 most of it. Measure again before changing them.
- Agents have no delete tool on purpose: documents move to archives. Only an admin erases, on the web page, for something that must not be kept.
- `internal/web` is plain templates and one small script, embedded in the program. Its content policy allows nothing inline and nothing from another site.
- `cmd/saerok/serve.go` looks up the caller's role on every request. `saerok ui` has no roles: its one-time link lets in the person at the computer.
- `cmd/saerok/service.go` writes the systemd, launchd and Task Scheduler definitions. CI has no Tailscale, so try a change by hand on all three: install, kill the process, stop, uninstall, and an update to a release that works and to one that does not. A background process on a Mac or on Windows does not have what your terminal has.
- `cmd/saerok/hook.go` must stay offline and silent on any error: it runs inside every Claude Code session. Hooks reach it only through `hooks/saerok-launch`; `scripts/plugin_test.py` checks that.
- The plugin is the whole repository: `.claude-plugin/plugin.json`, `hooks/hooks.json`, `skills/`. `plugin.json` has no `version` on purpose: the commit is the version, so a merge reaches everyone. With one, a forgotten bump would leave people on the old copy. Never add a `bin/` folder: claude.ai refuses plugins that have one.
- `saerok.version` is the release the plugin downloads. The plugin uses it for the hooks and nothing else, so raise it only when `cmd/saerok/hook.go` changed, and after that release is out: every raise makes each device download 7 MB. A change to the server or its tools reaches the devices through the server.
- After a release, sign it: `scripts/sign.sh v1.2.3`, on the machine that has the key. It rebuilds the programs and compares them first. `saerok update` takes no release without that signature. The key is not on GitHub and must not be put there. Without it, people have to run the installer once more to get a program with a new public key.
- `saerok update` runs in the old version. It asks the new one for `version` and `owners --db`, and reads what `service install` or a person wrote: keep those working.
- After a release, copy `saerok.rb` from it to `poorants/homebrew-tap`.
- `internal/store/testdata/corpus` is test data about Saerok's predecessor, engram. It does not describe this program.
