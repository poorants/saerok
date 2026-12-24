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

If Homebrew asks for the Command Line Tools, run `xcode-select --install` first, or use the script.

The two scripts above check the download and print the command that connects Claude Code. Run them again to upgrade. On anything else, build it with [Go](https://go.dev/dl/) 1.26 or newer: clone this repository and run `go install ./cmd/saerok`.

Restart Claude Code and tell it something worth keeping: *"Save to saerok why we chose SQLite."* In another session, ask about it.

Any other agent that can start a local MCP server works the same way: the command is `saerok mcp`.

## What you get

- **Documents, not scraps.** Knowledge is kept as Markdown documents that grow, linked to each other with `[[name]]`.
- **Small answers first.** A search returns a few short snippets with their place in the document. The agent asks for more only when it needs more, which saves tokens.
- **Nothing gets lost.** Every change keeps the version before it, with who changed it and why. Finished documents move to an archive, and links to a moved document keep working.
- **Korean, Japanese and Chinese search** works without extra setup, and so do identifiers such as `http_client_pool`.
- **A web page to look after it.** Read, edit, compare versions, and find broken links.
- **One memory for all your devices**, if you use [Tailscale](https://tailscale.com). No password, no open port.
- **Yours to take away.** `saerok export` writes everything out as plain Markdown.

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
| `saerok path` | Show where the database is |

The database is one file, readable only by you. Set `SAEROK_DB` to keep it somewhere else. Do not put it on a network drive or in a synced folder: SQLite needs a local disk.

## Planned

PostgreSQL as an option for large teams.

## Contributing

`go test ./...` runs everything, including a set of questions that guards search quality. A change to the ranking has to keep it passing.

## License

[MIT](LICENSE)
