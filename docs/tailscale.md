# One Saerok for all your devices

Your laptop's agent learns something in the morning, and your desktop's agent knows it in the afternoon. One device keeps the database, and the others reach it over [Tailscale](https://tailscale.com), a private network between your own devices.

There is no password to create and no port to open on your router. Tailscale already knows whose device is calling. Saerok lets in yours, and the people you add.

```text
laptop    Claude Code ──┐
                        ├── Tailscale ──▶ home server: saerok serve ── saerok.db
desktop   Claude Code ──┘                              saerok mcp   ──┘
```

## 1. Choose the device that keeps the database

Pick one that stays on: a home server, a small cloud machine, a desktop that does not sleep. While it is off, the other devices cannot read or save anything.

Install Tailscale on it and on every device that will use it, and sign in with the same account everywhere. `tailscale status` should list them all.

## 2. Start sharing

On the device you chose, [install Saerok](../README.md#start), then run:

```bash
saerok service install
```

On Windows, use a terminal opened with *Run as administrator*. If it does not find `saerok`, the installer printed where the program is: `& "$env:LOCALAPPDATA\Programs\saerok\saerok.exe" service install`.

This starts the server, keeps it running, and brings it back after a restart of the device. It prints the address of the web page and the command to use in the next step. To try it first without setting anything up, run `saerok serve`, and stop it with Ctrl+C.

The server listens on the device's Tailscale address only, so your Wi-Fi and the internet cannot see it.

If you already have documents there, they are shared as they are: `serve` uses the same database as `saerok mcp`.

## 3. Connect your other devices

On each one, run the command that was printed. The Connect page has it too. It looks like this:

```bash
claude mcp add --transport http --scope user saerok http://home.tail1234.ts.net:7236/mcp
```

In Claude's desktop app, enter the same address in the settings of the Saerok extension, under **Your Saerok server**. An agent that can only start a program takes `saerok mcp --server <address>`.

If that device already had a local Saerok, [move its documents](#from-one-computer-to-a-server) first.

The other devices need only Tailscale and an agent, not the `saerok` program.

## 4. Connect the sharing device itself

An agent on this device uses the database directly, not the network address:

```bash
claude mcp add --scope user saerok -- "$(command -v saerok)" mcp
```

Both can run at the same time. The extension of Claude's desktop app does the same with the word `local` in place of an address: on this device, enter that.

## 5. Check it

On one device, ask the agent: *"Save to saerok that our test server restarts every Sunday."* On another, ask: *"When does the test server restart?"* The web page shows the new document under the latest changes, on your phone as well.

## From one computer to a server

If the computer you began on becomes the server, there is nothing to move: `saerok service install` shares the documents that are there.

If another device is the server, take the documents over once. The extension of Claude's desktop app keeps them where the `saerok` program does, so [install that](../README.md#start) first if you only had the extension.

1. On the old computer, run `saerok export notes`.
2. Copy the `notes` folder to the server, and run `saerok import notes` there. A document that is on both sides gets the text of the imported one, and the text before stays in its history.
3. Connect the old computer to the server: `claude mcp remove --scope user saerok` and then the command of [step 3](#3-connect-your-other-devices), or enter the address in the extension.

The documents of the old computer stay in its own database, untouched. Earlier versions do not come along; to take those too, copy a `saerok backup` to a server that is still empty and run `saerok restore` on it.

## Keep it running

| Command | What it does |
|---|---|
| `saerok service install` | Set it up and start it. Run it again with other options to change them: `--port`, `--owner`, `--https` |
| `saerok service status` | Is it running, at which address, and where its log is |
| `saerok service restart` | Use it after Homebrew or winget updated the program |
| `saerok service auto-update on` | Go to each new release by itself, at night. `off` ends that |
| `saerok service stop` | Turn it off. It stays off, also after a restart of the device, until `saerok service start` |
| `saerok service uninstall` | Remove the service. The documents stay |

The service shares the database that `saerok path` shows at the moment you install it. It uses what your system has for this, and leaves alone what you set up by hand.

| | What it sets up | When it runs |
|---|---|---|
| Linux | A systemd service of your user. As root, one of the system | From the start of the device |
| macOS | A launch agent | While you are signed in to the Mac |
| Windows | A task named Saerok in Task Scheduler, which runs as you, without a window and without storing your password | From the start of the device, if Tailscale runs then too |

On Windows, Tailscale normally waits until someone signs in. Turn on [Run unattended](https://tailscale.com/kb/1088/run-unattended) in its menu, with the same Windows account, if Saerok should be there before that.

With Homebrew, `brew services start saerok` does the same. Use one or the other. Without systemd, for example in a container, let whatever starts your other programs run `saerok serve`.

## Keep it up to date

When there is a newer release, admins see it at the bottom of the web page. On the sharing device, run:

```bash
saerok update
```

It downloads the release and checks its signature, stops the server for a few seconds, copies the database, and starts the new version. If that one cannot open the database or does not answer, the old version and the old database are put back. The last three copies stay next to the database, in `before-update`.

To have this done every night between 4 and 5 o'clock:

```bash
saerok service auto-update on
```

A release that did not work is not tried again; Saerok waits for the next one. This is off unless you turn it on, because a new version may change the database so that an older one cannot open it. It needs a copy installed with the script: Homebrew and winget update their own.

The devices that connect to the server have nothing to update. They get its tools anew with each session.

## Who can get in

| Who is calling | Result |
|---|---|
| Your other devices, signed in to Tailscale as you | Allowed, as the owner |
| Someone else in your tailnet, or a person you shared the server with | Refused, until you let them in |
| A [tagged](https://tailscale.com/kb/1068/tags) device, such as a build machine | Refused, until you let its tag in |
| Another website open in a browser on your device | Refused |
| Programs on the sharing device itself | Refused: use `saerok mcp` and `saerok ui` there |

To let someone in, open the web page from another of your devices, go to **People**, and add their Tailscale account or a tag such as `tag:ci`. Someone who already tried and was refused is listed there. Changes count at once.

| Role | Can |
|---|---|
| Viewer | Search and read |
| Editor | Also write, edit, move and delete. A deleted document can be restored for 90 days |
| Admin | Also erase documents for good, and manage people |

Under **Whose repositories** on the same page you can name the GitHub accounts and organizations whose documents this server takes. An agent working in any other repository, such as an employer's, is then refused when it tries to save.

A role covers every document. Each change records the account that made it, and earlier versions are kept.

If the sharing device itself is tagged, it has no owner. Name one: `saerok service install --owner you@example.com`.

A device signed in as you is trusted as you, including anyone else who uses that device. The People page lists the devices that have connected. Remove a lost one in the [Tailscale admin console](https://login.tailscale.com/admin/machines); Saerok notices within a minute.

Tailscale encrypts everything between the devices, which is why the address starts with `http://`. That is fine for this address and only for it.

If you want `https://` anyway, turn on [HTTPS certificates](https://tailscale.com/kb/1153/enabling-https) for your tailnet and run `sudo tailscale set --operator=$USER` once on the sharing device. Then run `saerok service install --https`. The full name of the device appears in a public list of certificates.

`/healthz` answers `ok` to anyone who can reach the server, for a program that watches whether it runs.

## Backup

Everything is now in one place, so keep a copy somewhere else. This is safe while Saerok is running:

```bash
saerok backup --keep 30 ~/saerok-backups
```

It copies the whole database into one new file: documents, their earlier versions, and the list of people. It checks the copy, and leaves the newest 30.

To run it every night on Linux, save this as `~/.config/systemd/user/saerok-backup.service`:

```ini
[Unit]
Description=Back up Saerok

[Service]
Type=oneshot
ExecStart=%h/.local/bin/saerok backup --keep 30 %h/saerok-backups
```

and this as `~/.config/systemd/user/saerok-backup.timer`:

```ini
[Unit]
Description=Back up Saerok every night

[Timer]
OnCalendar=03:30
Persistent=true

[Install]
WantedBy=timers.target
```

```bash
systemctl --user daemon-reload
systemctl --user enable --now saerok-backup.timer
```

A copy on the same disk does not survive that disk. Copy the folder to another device too, for example from your laptop:

```bash
rsync -a home:saerok-backups/ ~/saerok-backups/
```

To go back to a backup:

```bash
saerok restore ~/saerok-backups/saerok-20260301T033000Z.db
```

The server can keep running. What was there before is saved next to the database, in `before-restore`, so a restore can be undone. The list of people goes back as well: check the People page for anyone you had removed since. A document you erased for good is still in the backups made before that; delete those files too if it must be gone.

`saerok export <folder>` is something else: only the current documents, as Markdown files for people and other programs.

## When it does not work

| Message | What to do |
|---|---|
| `Tailscale is not connected` | Run `tailscale up` on the sharing device |
| `address already in use` | Another `saerok serve` or the service is running, or choose another port with `--port` |
| `This Saerok belongs to …` | The device is signed in as someone else, or tagged. Sign in as you, or let it in on the People page |
| `this device is tagged` | Name the owner: `--owner you@example.com`, after `saerok serve` or `saerok service install` |
| `is not signed yet` | A release is signed a little after it appears. Try again later |
| `nothing answers at …` | The log, named below the message, says why it did not start |
| The agent cannot connect | Open the address with `curl` on that device. A timeout means Tailscale is off on one side, or your tailnet's [access rules](https://tailscale.com/kb/1018/acls) block the port |
