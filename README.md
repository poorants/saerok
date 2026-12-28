<h1 align="center">Saerok 새록</h1>

<p align="center"><b>Your coding agent worked it out once. Saerok brings it back.</b></p>

<p align="center">One shared knowledge base and long-term memory for all your coding agents.<br>What one session learns, every other session and device finds. Run it as your own server over Tailscale, or on one computer.</p>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/page-dark.png">
  <img alt="A document in the Saerok web page, with its links and history beside it" src="docs/page-light.png">
</picture>

---

*Saerok* comes from the Korean *saerok-saerok* (새록새록): a memory coming back, fresh and vivid.

An agent session ends and its conclusions go with it. The next one investigates the same thing again. With Saerok, the agent writes down what it concluded, and every later session, in any repository, searches that before starting over.

```text
You     Why did we drop the vector index?

Agent   brain_search "why did we drop the vector index"

        acme/shared/resources/search-ranking.md
          Search ranking > Why lexical only
          Measured with and without a vector channel: recall was the same…
```

> **Status: early preview.** The database format may still change.

## Start

**macOS (Apple silicon) and Linux**

```bash
curl -fsSL https://raw.githubusercontent.com/poorants/saerok/main/install.sh | sh
```

**Windows**, in PowerShell

```powershell
irm https://raw.githubusercontent.com/poorants/saerok/main/install.ps1 | iex
```

**Homebrew**, on macOS (Apple silicon) and Linux

```bash
brew install poorants/tap/saerok
claude mcp add --scope user saerok -- "$(brew --prefix)/bin/saerok" mcp
```

The two scripts above check the download and print the command that connects Claude Code. Later, `saerok update` brings a newer release, and `brew upgrade saerok` does with Homebrew. On anything else, build it with [Go](https://go.dev/dl/) 1.26 or newer: clone this repository and run `go install ./cmd/saerok`.

Then add the plugin. It reminds Claude to search before it investigates, and to save what is worth keeping when you wrap up:

```bash
claude plugin install saerok --marketplace poorants/saerok
```

Restart Claude Code. Any other agent that can start a local MCP server works the same way: the command is `saerok mcp`. With a server, it is `saerok mcp --server <address>`, or the agent connects to the address itself.

**Claude's desktop app**: there are two extensions, one for each of the [two ways to run it](#two-ways-to-run-it). Download one from [the newest release](https://github.com/poorants/saerok/releases/latest):

| | For | It asks for |
|---|---|---|
| **Saerok** (`saerok-<version>.mcpb`) | All your devices, with one database on [your server](docs/tailscale.md) | The address of the server |
| **Saerok Local** (`saerok-local-<version>.mcpb`) | This computer only | Nothing |

In the app, open **Settings → Desktop app → Extensions → Manage → Advanced settings → Install Extension…** and choose the file. After you save the address of your server, switch the extension on.

## Try it

Say these to your agent in a git repository that has a remote:

1. **Save a decision.** *"Save to saerok why we chose SQLite over PostgreSQL: one file to back up, and nobody has to run a server."* The agent looks for a document on the subject, then extends it or writes a new one, with a note on why.
2. **Get it back.** In a new session: *"Why do we use SQLite here?"* The agent searches Saerok before it reads through the code, and answers from the document.
3. **Bring in what you have.** *"Bring this repository's notes into saerok."* The agent shows a table of what would go where, and saves nothing until you agree.
4. **Look after it.** *"Check the links in saerok."* The agent lists broken links and documents nothing links to, and offers to put them right.

## What you get

- **Documents, not scraps.** Knowledge is kept as Markdown documents that grow, linked to each other with `[[name]]`.
- **Small answers first.** A search returns a few short snippets with their place in the document. The agent asks for more only when it needs more, which saves tokens.
- **It learns which documents answer.** When a document was the answer, the agent says so, and the next similar question finds it first.
- **Nothing gets lost.** Every change keeps the version before it, with who changed it and why. Finished documents move to an archive, and links to a moved document keep working.
- **Korean, Japanese and Chinese search** works without extra setup, and so do identifiers such as `http_client_pool`.
- **A web page to look after it.** Read, edit, compare versions, and find broken links.
- **Pictures for reference.** Say *"keep this design in saerok"*: a document can show a screen or a design, found by the words that describe it. Saerok keeps a small copy, just large enough for an agent to rebuild the screen from. The original stays with you.
- **One memory for all your devices**, if you use [Tailscale](https://tailscale.com). No password, no open port.
- **In the Claude apps too**, if you want. claude.ai and the Claude apps on your phone can search the documents you choose through [a connector](docs/connector.md), and change them if you say so. Tailscale Funnel gives it the public address it needs, without a domain. It is off until you turn it on.
- **Yours to take away.** `saerok export` writes everything out as plain Markdown, and `saerok backup` copies the whole database, history included.

## Two ways to run it

| | One server for all your devices | On one computer |
|---|---|---|
| Who shares the documents | Every session, on every device, and the people you let in | Every session on this computer |
| Where they are kept | In one database on the device you choose | In one database on this computer |
| What it needs | [Tailscale](https://tailscale.com) on each device, and one device that stays on. Tailscale is also the sign-in | Nothing else |
| Best for | More than one device, or working with others | A single computer, or a first try |
| Start | `saerok service install` on the device that stays on | Your agent starts it |
| Web page | The address it prints | `saerok ui` |

You can begin on one computer and [move to a server later](docs/tailscale.md#from-one-computer-to-a-server) with your documents. [The step-by-step guide](docs/tailscale.md) covers setting the server up, connecting devices, letting people in, keeping it running, and backup.

claude.ai and the Claude apps cannot reach either of them. If you want them to search and read your documents, or a part, a server can open [a separate door](docs/connector.md) for them. It can also let them write, if you say so. It is off until you turn it on, and Claude gets in only after you say yes on a page in your own network.

## Where a document lives

```text
acme/webapp/projects/checkout-redesign.md     work that will end
acme/webapp/areas/deployment.md               something you keep running
acme/webapp/resources/payment-api-limits.md   reference
acme/webapp/archives/old-login.md             finished, still findable
acme/shared/resources/git-conventions.md      belongs to no single repository
```

The first two parts are the owner and name of the repository. The agent takes them from git.

## Commands

| Command | What it does |
|---|---|
| `saerok mcp` | The MCP server. Your agent starts it. With `--server <address>`, or that address in `SAEROK_SERVER`, it uses the documents of your server instead of the ones here |
| `saerok ui` | Open the web page for this computer |
| `saerok serve` | Share the database and the web page with your devices over Tailscale, until you stop it |
| `saerok service install` | Keep `saerok serve` running in the background, also after a restart. `status`, `stop`, `start`, `restart`, `auto-update` and `uninstall` go with it |
| `saerok connector [on \| off]` | Let the Claude apps search and read the documents you choose, or all, through your server, and with `--write yes` change them. [Needs a public name](docs/connector.md) |
| `saerok update` | Go to the newest release. A server that runs here comes along, and if the new one does not work, everything goes back to how it was. `--check` only looks |
| `saerok search "<question>"` | Search from the terminal |
| `saerok image <file>` | Keep a small copy of a picture and print the line that shows it in a document. Agents use this, or the server's address, by themselves |
| `saerok import --into owner/repo <folder>` | Add Markdown files laid out in the folders above |
| `saerok export <folder>` | Write every document out as Markdown |
| `saerok backup --keep 30 <folder>` | Copy the whole database, check the copy, and keep the newest 30. Safe while others use it |
| `saerok restore <file>` | Go back to a backup. What was there before is saved first |
| `saerok owners acme you` | Only take documents of these owners' repositories. `--all` takes everyone's again |
| `saerok path` | Show where the database is |

The database is one file, readable only by you. Set `SAEROK_DB` to keep it somewhere else. Do not put it on a network drive or in a synced folder: SQLite needs a local disk.

A picture is kept at 768 pixels on its longer side, as a JPEG of some 15 to 60 KB, in the same file as the documents. All together may take 100 MB. One that no document shows any more is removed after 90 days.

## The reminders

The plugin speaks at three moments, in every session and only to Claude:

- **When a session opens**: this brain holds what you know, your projects, plans, services and decisions. Search it before answering about them or reading through the code.
- **When you say goodbye**, in Korean or English, such as "wrap up" or "마무리하자": save what is worth keeping.
- **In a long session**, at most every 30 minutes: is there something worth saving?

The first session after an install or an update downloads the matching `saerok` release from this repository's GitHub releases and compares it with the release's checksums. The hooks start it through `git`, because Git brings a shell on Windows too.

After that the reminders use no network. They read the address of the git remote, and look for a goodbye in your message without storing or sending it. If anything goes wrong they stay silent. To change them, set these variables:

| Variable | Effect |
|---|---|
| `SAEROK_CAPTURE_DISABLE=1` | No reminders |
| `SAEROK_CAPTURE_COOLDOWN_MIN=60` | At most one an hour in a long session |
| `SAEROK_CAPTURE_PHRASES="see you, 퇴근"` | Your own words for goodbye, instead of the built-in ones |
| `SAEROK_CAPTURE_OWNERS="acme, you"` | Only in repositories of these owners, and not outside a repository |

## Privacy

Saerok has no account, no telemetry, and no server of ours. Nothing reaches the author.

- **What is kept:** the documents your agent or you save, with their pictures and history, who changed them and why, and which document answered which question. They are in one database file on your computer, or on the server you run yourself. A server also keeps the name and Tailscale account of each person and device that uses it, and when a device was first and last seen. The plugin does not record your conversations.
- **Who sees it:** what your agent reads from Saerok becomes part of its conversation, so it goes to the provider of the model you use, like any file the agent opens. With `saerok serve`, the people you let in see it too. With the connector, which is off until you turn it on, Claude can read the documents you share over the internet, for whoever you allow.
- **What goes over the network:** the download from GitHub. A server also asks GitHub once a day which release is the newest, and tells its admins on the web page. It sends nothing about you or itself, but GitHub sees the address it asks from, as with any visit. `SAEROK_UPDATE_CHECK_DISABLE=1` in its environment turns that off. With `saerok serve` there is also the traffic between your own devices over Tailscale. With the connector there are also the requests from Claude's servers, and its page asks your public name whether it is there.
- **How long:** until you erase it. A deleted document stays in the trash for 90 days, and can be restored on the web page. Moving a document to the archive keeps it. An admin can erase one for good on the web page; backups and exports you made earlier still have it. Deleting the database file (`saerok path` shows it) removes everything.

## When something does not work

| What you see | What to do |
|---|---|
| The agent says it has no `brain_*` tools | `claude mcp list` should show `saerok` as connected. If it does not, add it again with the command from [Start](#start) and restart Claude Code |
| No reminders | If `SAEROK_CAPTURE_OWNERS` is set, they need a git repository of one of those owners, with a remote named `origin`. Otherwise start Claude Code with `claude --debug` to see why the program could not be downloaded |
| The agent is refused an owner | `saerok owners` limits whose repositories are taken. `saerok owners --all` takes everyone's |

Anything else: [open an issue](https://github.com/poorants/saerok/issues). For a security problem, see [SECURITY.md](SECURITY.md).

## Coming from engram

Saerok grew out of engram, an earlier server that is no longer public. `go run ./cmd/engram-import <backup.sql.gz> <new.db>`, in a clone of this repository, reads a backup of an engram server and brings over the documents, their history, former paths and votes. It does not touch engram.

## Planned

PostgreSQL as an option for large teams.

## Contributing

`go test ./...` runs everything, including a set of questions that guards search quality. A change to the ranking has to keep it passing.

## License

[MIT](LICENSE)
