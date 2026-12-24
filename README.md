<h1 align="center">Saerok 새록</h1>

<p align="center"><b>Your coding agent worked it out once. Saerok brings it back.</b></p>

<p align="center">A knowledge base for coding agents, with a web page for you. One program, one SQLite file, no account.</p>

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

The two scripts above check the download and print the command that connects Claude Code. Run them again to upgrade. On anything else, build it with [Go](https://go.dev/dl/) 1.26 or newer: clone this repository and run `go install ./cmd/saerok`.

Then add the plugin. It reminds Claude to search before it investigates, and to save what is worth keeping when you wrap up:

```bash
claude plugin install saerok --marketplace poorants/saerok
```

Restart Claude Code and tell it something worth keeping: *"Save to saerok why we chose SQLite."* In another session, ask about it.

Any other agent that can start a local MCP server works the same way: the command is `saerok mcp`.

## What you get

- **Documents, not scraps.** Knowledge is kept as Markdown documents that grow, linked to each other with `[[name]]`.
- **Small answers first.** A search returns a few short snippets with their place in the document. The agent asks for more only when it needs more, which saves tokens.
- **It learns which documents answer.** When a document was the answer, the agent says so, and the next similar question finds it first.
- **Nothing gets lost.** Every change keeps the version before it, with who changed it and why. Finished documents move to an archive, and links to a moved document keep working.
- **Korean, Japanese and Chinese search** works without extra setup, and so do identifiers such as `http_client_pool`.
- **A web page to look after it.** Read, edit, compare versions, and find broken links.
- **One memory for all your devices**, if you use [Tailscale](https://tailscale.com). No password, no open port.
- **Yours to take away.** `saerok export` writes everything out as plain Markdown, and `saerok backup` copies the whole database, history included.

## Two ways to run it

| | On one computer | One server for all your devices |
|---|---|---|
| Start | Your agent starts it | `saerok serve` on the device that stays on |
| Web page | `saerok ui` | The address `serve` prints |
| Who gets in | You, on that computer | You, and the people you let in on the People page |
| Sign-in | None | Tailscale already knows who is calling |

[The step-by-step guide](docs/tailscale.md) for a server covers connecting devices, letting people in, keeping it running, and backup.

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
| `saerok mcp` | The MCP server. Your agent starts it |
| `saerok ui` | Open the web page for this computer |
| `saerok serve` | Share the database and the web page with your devices over Tailscale |
| `saerok search "<question>"` | Search from the terminal |
| `saerok import --into owner/repo <folder>` | Add Markdown files laid out in the folders above |
| `saerok export <folder>` | Write every document out as Markdown |
| `saerok backup --keep 30 <folder>` | Copy the whole database, check the copy, and keep the newest 30. Safe while others use it |
| `saerok restore <file>` | Go back to a backup. What was there before is saved first |
| `saerok owners acme you` | Only take documents of these owners' repositories. `--all` takes everyone's again |
| `saerok path` | Show where the database is |

The database is one file, readable only by you. Set `SAEROK_DB` to keep it somewhere else. Do not put it on a network drive or in a synced folder: SQLite needs a local disk.

## The reminders

The plugin speaks at three moments, only in a git repository with a remote, and only to Claude:

- **When a session opens**: this repository has documents, search them before reading through the code.
- **When you say goodbye**, in Korean or English, such as "wrap up" or "마무리하자": save what is worth keeping.
- **In a long session**, at most every 30 minutes: is there something worth saving?

It downloads the matching `saerok` release once and checks it. The reminders themselves use no network and read nothing but the address of the git remote. If anything goes wrong they stay silent. To change them, set these variables:

| Variable | Effect |
|---|---|
| `SAEROK_CAPTURE_DISABLE=1` | No reminders |
| `SAEROK_CAPTURE_COOLDOWN_MIN=60` | At most one an hour in a long session |
| `SAEROK_CAPTURE_PHRASES="see you, 퇴근"` | Your own words for goodbye, instead of the built-in ones |
| `SAEROK_CAPTURE_OWNERS="acme, you"` | Only in repositories of these owners |

## Coming from engram

Saerok grew out of engram, an earlier server that is no longer public. `go run ./cmd/engram-import <backup.sql.gz> <new.db>`, in a clone of this repository, reads a backup of an engram server and brings over the documents, their history, former paths and votes. It does not touch engram.

## Planned

PostgreSQL as an option for large teams.

## Contributing

`go test ./...` runs everything, including a set of questions that guards search quality. A change to the ranking has to keep it passing.

## License

[MIT](LICENSE)
