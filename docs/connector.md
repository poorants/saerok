# Your documents in the Claude apps

claude.ai and the Claude apps call a connector from Anthropic's servers, so they cannot reach a server on your private network. `saerok serve` can open a second, small door for them. Through it they search and read the documents you choose, or all of them. If you say so, they can also change them.

It is off until you turn it on. Your documents are then reachable from the internet for whoever you allow, so read [what could go wrong](#what-could-go-wrong) first.

```text
the internet                     │ your Tailscale network
                                 │
Claude's servers ── https ──▶ your web server ──▶ connector ── reads ──┐
                              or tunnel             127.0.0.1:7237     │
                                 │                                 saerok.db
                                 │                                     │
                                 │  your devices ──▶ saerok serve ─────┘
                                 │  you say yes here
```

You need `saerok serve` [running over Tailscale](tailscale.md), and a public name for the device it runs on. You need no other service, and no other account.

## 1. Give it a public name

The connector listens on `127.0.0.1:7237` only. What makes it public is something you start, and can stop. Claude connects to port 443 only.

**With Tailscale Funnel**, which needs no domain, no open port and no other service. The name is the one the device has in your tailnet, such as `home.tail1234.ts.net`. On the server:

```bash
tailscale serve status             # is port 443 free?
tailscale funnel --bg 7237
```

- The first time, Tailscale gives you a link to allow Funnel in your tailnet. That adds this to your policy file. It lets your devices use Funnel, and opens nothing by itself:

  ```json
  "nodeAttrs": [{"target": ["autogroup:member"], "attr": ["funnel"]}]
  ```
- If Linux answers that access is denied, run `sudo tailscale set --operator=$USER` once, or put `sudo` before both commands.
- If something else is on port 443, move it to another port first, such as `tailscale serve --bg --https=8445 http://127.0.0.1:8081`. The command above would take its place, and Funnel opens the whole port.
- Only the connector becomes public. `saerok serve` stays on its own port, in your tailnet only.
- [Tailscale limits how much goes through](https://tailscale.com/docs/features/tailscale-funnel), which is enough for this.

**With a web server and a domain that you already have.** Point a name such as `kb.example.com` to the device, and pass it on. With [Caddy](https://caddyserver.com), which also gets the certificate:

```text
kb.example.com {
	reverse_proxy 127.0.0.1:7237
}
```

**With another tunnel**, let it pass requests on to `http://127.0.0.1:7237`.

Whichever you take, it has to add the caller's address as the last entry of `X-Forwarded-For`. Funnel and Caddy do. If something else stands before it, such as a content network, the address is wrong and every request is refused.

## 2. Turn it on

Open the web page of your server, then **Connect → Claude apps**. Enter the name, choose what Claude may read, and press **Turn on**. The page says whether the name leads to the connector, and if not, what is in the way.

Or on the server itself:

```bash
saerok connector on --url kb.example.com --all
saerok connector on --url kb.example.com --share acme/webapp --share acme/shared/resources --hide acme/shared/resources/hiring
saerok connector status
```

`--share` and `--hide` take an owner, `owner/repo`, `owner/repo/area`, a folder below it, or one document. `--hide` wins. `saerok connector list` prints what may be read. A new document in a shared place can be read without asking you again.

A document is shown as it is written. The name in a `[[link]]` to a hidden document can be read there, though the document cannot.

### Let Claude write

Reading is all Claude may do until you check **Claude may also write, move and delete there**, or run `saerok connector on --write yes`. It then gets the tools your coding agents have, for the documents you share and no others. This counts at once for everyone who is connected; Claude may need the connector to be disconnected and connected again before it shows the new tools.

- A text that is replaced stays in the history, and the author of a change made here ends in "(Claude app)".
- A deleted document stays in the trash for 90 days. You find it under **Changes → Deleted documents**.
- Where something is hidden because it looks like a password, Claude can change the text around it, but not replace or remove it.

## 3. Add it in Claude

1. On a device in your Tailscale network, open [Claude's connectors](https://claude.ai/customize/connectors), then **+ Add → Add custom connector**.
2. Enter your address with `/mcp` at the end, such as `https://home.tail1234.ts.net/mcp`. If Claude asks how to sign in, take **OAuth**, and as the OAuth client the one that is Claude's own (called *Claude's OAuth client (CIMD)* or *Claude's published identity*). In a Team or Enterprise plan, an owner adds it for the organization first.
3. Your browser comes to a page of your own Saerok: **Allow Claude to read your documents?**, or *to read and change* them if you let it write. Press **Allow**.

That page opens only for devices in your tailnet, and only an admin can say yes. Your Tailscale account is the sign-in, so its second factor counts here too. Say yes only if you added the connector yourself a moment ago.

It then works in the apps on every device, also outside your tailnet. The connector tells Claude to search Saerok first when you ask about your own things. If it does not, say so in the instructions of the project or in your preferences: "Search Saerok before you answer questions about my projects and decisions."

You are asked again after 180 days, or 30 days without use.

## 4. Be told

If the environment variable `SAEROK_ALERT` of `saerok serve` names a program, it is run with one line of text on its input, to pass on to a chat or your mail:

```bash
#!/bin/sh
exec curl -fsS --max-time 20 --data-binary @- https://ntfy.sh/your-own-topic
```

It is told when someone allows Claude, when someone reads for the first time or after 12 quiet hours, when a used or wrong token comes, and when the reading limit is reached. The same news comes at most once an hour. The last things that were read are on the **Claude apps** page.

## Turning it off

- **Turn off** on the page, or `saerok connector off`. Nothing can be read from that moment. Turned on again, the same people are connected again.
- **Disconnect** on the page ends one connection, and `saerok connector end` ends all. Claude then has to ask again.
- Someone who is no longer an admin is disconnected at once.
- To close the door for good, also take the name out of your web server, or run `tailscale funnel --https=443 off`.

Removing the connector in Claude only makes Claude forget it.

## How it is protected

- **Reading only, unless you allow more.** It has three tools: search, open a document, look at a picture. It is a process of its own that opens the documents read-only, and it has no web page. People, devices and accounts never go out. With writing on, it opens the documents to change them too, and earlier versions of a shared document can be read.
- **The sign-in follows the [MCP specification](https://modelcontextprotocol.io/specification/2026-07-28/basic/authorization)**: OAuth 2.1 with PKCE. Only Claude can be connected, and people are only sent back to Claude's address. Codes work once and for a minute, access tokens for 15 minutes, and refresh tokens once. When one comes a second time, the connection ends. Only hashes of them are kept, in a file beside the database that ends in `-connector.db`.
- **Only Claude's servers get a token or a document**, by [the addresses Anthropic publishes](https://platform.claude.com/docs/en/api/ip-addresses). Others use those addresses too, so this comes on top of the token, not in place of it.
- **It hides what looks like a password, key or token**, in searches and documents alike. It knows the usual forms, and a value after a name such as `password:`. It cannot know one that looks like an ordinary word, or one in a picture.
- **It gives out only so much**: 400 KB in an hour and four times that in a day, for everyone together. You can change the first. Someone who gets in cannot copy everything at once.

## What could go wrong

| If | Then |
|---|---|
| Someone gets into your Claude account | They can read what is shared, as fast as the limit allows, for as long as the connection is there. If you let Claude write, they can also change and delete it; you find that in the history and the trash. They cannot erase anything for good. Protect that account well |
| Someone gets into your Tailscale account | They reach `saerok serve` itself, connector or not |
| Someone sends you a link that ends at the **Allow** page | If you say yes, their Claude reads your documents. That is why the page asks every time |
| A web page or mail that Claude reads tells it to look something up in Saerok and pass it on | Claude may do it, or change documents if you let it write. Do not use the connector in the same conversation as sources you do not trust, and share nothing that must not leave |
| The connector itself has a flaw | It can reach the whole database file as the account it runs as |
| A password is in a shared document | It is hidden if it looks like one, and out if not. Do not keep any in Saerok |

What was read cannot be called back, and Claude's conversations keep what they looked up.
