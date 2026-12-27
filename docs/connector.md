# Saerok as a connector in claude.ai

claude.ai and the Claude apps call a connector from Anthropic's servers, so they cannot reach a server on your private network. `saerok connector` is a second, small door for them. It lets them search and read the documents you choose, or all of them, and nothing else.

It is off unless you run it. Your documents are then one sign-in away from the internet, so read [what could go wrong](#what-could-go-wrong) first.

```text
claude.ai ── internet ──▶ Cloudflare: sign-in ── tunnel ──▶ saerok connector ── reads ── saerok.db
                                                                                          │
your devices ─────────────── Tailscale ───────────────────▶ saerok serve ── reads, writes ┘
```

What it does by itself:

- **Only what you name goes out.** Without `--share` or `--all` it does not start. Other documents are not found, not opened, and not named as links. Earlier versions, people, devices and accounts never go out.
- **Reading only.** It has three tools: search, open a document, look at a picture. It opens the database read-only, and has no web page.
- **It does not sign anyone in.** A service made for that does, as the [MCP specification](https://modelcontextprotocol.io/specification/2026-07-28/basic/authorization) provides. Saerok checks on every request that the token was signed by that service, for this server, is still valid, and belongs to someone you named with `--allow`.
- **Only Claude's servers get an answer**, by [the addresses Anthropic publishes](https://platform.claude.com/docs/en/api/ip-addresses). Others use those addresses too, so this comes on top of the sign-in, not in place of it.
- **It hides what looks like a password, key or token**, in searches and documents alike. It knows the usual forms, and a value after a name such as `password:`. It cannot know one that looks like an ordinary word, or one in a picture, so still keep secrets out of Saerok.
- **It gives out only so much**: 400 KB in an hour and four times that in a day, for everyone together. `--limit` changes the first. Someone who gets in cannot copy everything at once.
- **It tells you who comes in**, if you give it a program for that with [`--alert`](#5-be-told).
- **It listens on `127.0.0.1` only.** What makes it public is a tunnel that you start, and stop.

## 1. Choose what goes out

`--share` and `--hide` take an owner, `owner/repo`, `owner/repo/area`, a folder below it, or one document. `--hide` wins. `--list` prints the documents that would go out, and stops:

```bash
saerok connector --share acme/webapp --share acme/shared/resources --hide acme/shared/resources/hiring --list
```

`--all`, in place of `--share`, lets every document out. `--hide` still works with it.

Read the list. A new document in a shared place goes out without asking, so share narrow places. If you move a hidden document to a shared place, it goes out too.

A document that is shared goes out as it is written. The name in a `[[link]]` to a hidden document can be read there, though the document cannot.

## 2. Put a sign-in in front

### With Cloudflare Access

You need a domain on Cloudflare. In the Cloudflare dashboard:

1. **A tunnel.** Install `cloudflared` on the device with the database, create a [tunnel](https://developers.cloudflare.com/cloudflare-one/networks/connectors/cloudflare-tunnel/), and give it a public hostname, such as `kb.example.com`, that goes to `http://127.0.0.1:7237`.
2. **An Access application.** Under **Zero Trust → Access controls → Applications**, add a self-hosted application for the same hostname, with one policy: allow your email address. Do this before you start Saerok's side.
3. **Managed OAuth.** In the application's **Advanced settings**, turn on [Managed OAuth](https://developers.cloudflare.com/cloudflare-one/access-controls/applications/http-apps/managed-oauth/), and add `https://claude.ai/api/mcp/auth_callback` to the allowed redirect URIs. Without that entry, Claude cannot register.
4. Copy the application's **AUD tag**.

Ask for a second factor. With Google as the sign-in, that is the second factor of the Google account. Cloudflare can also [ask for one itself](https://developers.cloudflare.com/cloudflare-one/access-controls/policies/mfa-requirements/). Saerok cannot see whether one was used. Leave only the sign-in method you use turned on.

Then, on the device with the database:

```bash
saerok connector --share acme/webapp --allow you@example.com \
  --cf-team https://yourteam.cloudflareaccess.com --aud <AUD tag>
```

### With another OAuth server

Any OAuth 2.1 server will do that

- signs its access tokens as JWTs, with a public key it publishes,
- writes the address of this server into them as the audience (`aud`), and
- lets Claude register, by a client ID metadata document or dynamic registration, or gives you a client ID to enter in Claude.

Signing in with Google or GitHub directly does not do this; a service such as Keycloak or Auth0 can stand in between.

```bash
saerok connector --share acme/webapp --allow you@example.com \
  --issuer https://login.example.com --url https://kb.example.com/mcp
```

`--allow` takes the email address if the token says it is verified, or else the subject (`sub`). Give the tunnel or proxy the same port, `7237`. It must send the caller's address on as the last entry of `X-Forwarded-For`, as most do; without it, requests are refused.

## 3. Add it in Claude

In claude.ai, open **Customize → Connectors → Add custom connector**, and enter `https://kb.example.com/mcp`. Sign in when asked. It then works in the apps too, and you can turn it on in a project. The connector's tools can be allowed or blocked one by one there.

## 4. Keep it running

`saerok service` does not manage the connector. With systemd, next to a `saerok.service`:

```ini
[Unit]
Description=Saerok connector
After=saerok.service network-online.target
PartOf=saerok.service

[Service]
ExecStart=/usr/local/bin/saerok connector --share acme/webapp --allow you@example.com --cf-team https://yourteam.cloudflareaccess.com --aud <AUD tag>
Restart=always
RestartSec=5

[Install]
WantedBy=saerok.service
```

`PartOf` stops it while `saerok update` changes the database. It has to run as the account that owns the database. It writes one line for each use, with who, which tool, and what was asked, and one for each refusal.

## 5. Be told

`--alert PROGRAM` runs a program of yours with one line of text on its input, to pass on to a chat or your mail:

```bash
#!/bin/sh
exec curl -fsS --max-time 20 --data-binary @- https://ntfy.sh/your-own-topic
```

It is told when someone comes in for the first time or after 12 quiet hours, when someone who signed in is not one of `--allow`, when a request got past the sign-in without a valid token, and when the reading limit is reached. The same news comes at most once an hour. What was read is in the log, not in the message.

## Turning it off

Each of these is enough:

- Stop `saerok connector`. Your own devices do not notice.
- Stop the tunnel, or delete its hostname.
- Remove the policy of the Access application. That ends the sign-ins that were given out, at the latest when the current token runs out (15 minutes unless you changed it).

Removing the connector in Claude only makes Claude forget it.

## What could go wrong

| If | Then |
|---|---|
| Someone gets into your sign-in account | They can read what is shared, as fast as `--limit` allows, if they also use Claude. `--alert` tells you. They cannot change or erase anything, or read the others. Protect that account with a passkey |
| Someone gets into your Claude account | The same, for as long as the connector is there |
| A web page or mail that Claude reads tells it to look something up in Saerok and pass it on | Claude may do it. Do not use the connector in the same conversation as sources you do not trust, and share nothing that must not leave |
| `saerok connector` itself has a flaw | It can reach the whole database file, though only to read it |
| A password is in a shared document | It is hidden if it looks like one, and out if not. Do not keep any in Saerok |

What was read cannot be called back, and Claude's conversations keep what they looked up.
