# Setting up a machine: procedure for an agent

This procedure sets up one more machine in a working deployment of this fork. Run the branch that
matches the job, then **Verify**. It is written for an AI agent working on the machine with the
user. A person can follow it too.

The deployment has three parts:

- **Server**: one CLIProxyAPI container holding the Claude accounts. It is reachable only over
  Tailscale, at `https://<proxy-host>.<tailnet>.ts.net`.
- **Clients**: each laptop runs **claude-relay** on `http://127.0.0.1:8318`, and Claude Code (T3
  Code, the desktop app, the CLI) points there. The relay sends messages to the server while it is
  reachable and falls back to the laptop's own claude.ai login when it is not.
- **Accounts**: the Claude logins (`claude-*.json`) and `reset-aware.state` (their known reset
  times), in the server's auth folder.

## First: the site sheet and the key

This file names no real hosts or keys, because the repository is public. The owner keeps a private
**site sheet** with the facts of their deployment: the proxy address, the server and how to reach
it, and where the keys are. Ask for it before doing anything, and take every host, path and name
from it.

There are two keys:

- **API key** (`sk-cpa-...`): clients use it, through `CLIPROXY_KEY` in `~/.cliproxy`.
- **Management key**: logs in to the panel.

Get a key from the user through a secret prompt, or read it where the site sheet says it is. It
stays in `~/.cliproxy`, `secrets.txt` and the server's `config.yaml`. Keep it out of chat
output, logs, commits and command lines that are echoed back: redact it in anything you print.

## Rules that keep it working

These are the mistakes that break the setup without an obvious error.

1. **One proxy per set of accounts.** A Claude login's refresh token changes when it is used, so
   two proxies holding copies of the same account files log each other out. To move accounts:
   stop the old proxy, copy the files, then start the new one, in that order.
2. **Clients keep their claude.ai login.** In `~/.claude/settings.json`, `env` holds only
   `ANTHROPIC_BASE_URL=http://127.0.0.1:8318`. `ANTHROPIC_AUTH_TOKEN` and `ANTHROPIC_API_KEY`
   stay absent there, because either one replaces the login that the fallback depends on. The
   relay supplies the proxy key itself.
3. **Routing:** the config has `routing.strategy: reset-aware` and `session-affinity: false`.
   With affinity on, a conversation sticks to the account it started on (see FORK.md).
4. **The proxy listens on `127.0.0.1:8317` inside its container.** Only Tailscale Serve, which runs
   in the same container or network namespace, reaches it. No LAN port is published.
5. **Client devices use Tailscale DNS.** A device with "Use Tailscale DNS" off cannot resolve
   the proxy's name: Safari reports "server can't be found" even though Tailscale is connected.
   On iOS, DNS filters such as AdGuard Pro take the same VPN slot. Put filtering in the
   tailnet's global nameservers instead of on the device.

## Branch A: a new Windows laptop or desktop

1. **Check the fallback login.** Claude Code on this machine is signed in with a claude.ai
   account: `claude auth status` shows `"authMethod": "claude.ai"`, or T3 Code is signed in.
   Done when the login is confirmed, or when the user accepts having no fallback.
2. **Install the relay.** Run the installer from the latest `claude-relay-v*` release, with the
   site sheet's proxy address and the API key:
   ```powershell
   $f = "$env:TEMP\install-relay.ps1"
   Invoke-WebRequest https://github.com/tgrover24/CLIProxyAPI/releases/latest/download/install-relay.ps1 -OutFile $f -UseBasicParsing
   powershell -ExecutionPolicy Bypass -File $f -Url <proxy-url> -Key <API key>
   ```
   The repository's releases are all claude-relay releases, so `latest` is the newest relay.
   Done when the installer prints the
   relay status, with "messages go to: proxy" if Tailscale is connected. If it says the relay
   did not start, stop and tell the user: security software may have blocked it.
3. **Restart Claude Code.** The user starts a new T3 Code thread, or restarts the app.
4. Run **Verify**.

The installer is safe to run again, which is also how to update the relay. `uninstall-relay.ps1`
in the same release undoes it.

## Branch B: a new macOS or Linux machine

There is no installer yet, so set the same pieces up by hand. Notifications only go to the
relay's log on these systems.

1. **Build** the relay from this repository with Go 1.26 or later:
   `cd deploy/client/relay && go build -trimpath -o ~/.local/bin/claude-relay .`
2. **Write `~/.cliproxy`** with mode 600:
   ```
   CLIPROXY_URL=<proxy-url>
   CLIPROXY_KEY=<API key>
   ```
3. **Start it at login** and start it now: a launchd agent on macOS
   (`~/Library/LaunchAgents/`, with `RunAtLoad` and `KeepAlive`), or a `systemctl --user`
   service on Linux. Done when `curl -s http://127.0.0.1:8318/relay/status` answers.
4. **Point Claude Code at it** following rule 2, keeping a backup of `settings.json`.
5. Run **Verify**.

## Branch C: a new or rebuilt server

Only one server holds the accounts at a time (rule 1). If another proxy holds them, stop it first.
If the server is new, the site sheet and the clients' `~/.cliproxy` files also need its new
address.

**On Unraid 7 or later**, with SSH as root:

1. **Make the folders:**
   `mkdir -p /mnt/user/appdata/cliproxyapi/{auths,logs,tailscale}`, with `auths` and
   `tailscale` set to mode 700.
2. **Write `config.yaml`** into that folder from `deploy/tailnet/config.example.yaml`. Replace
   `__API_KEY__` and `__MANAGEMENT_KEY__` with the existing keys, so the clients keep working,
   and set the file to mode 600. Unraid has no Python: edit files on the agent's machine and
   copy them over with `scp`.
3. **Copy in the accounts** (`claude-*.json` and `reset-aware.state`) from the old server's
   auth folder or a backup, into `auths/`.
4. **Install the template.** Copy `deploy/unraid/my-cliproxyapi.xml` to
   `/boot/config/plugins/dockerMan/templates-user/my-cliproxyapi.xml`. Change
   `TailscaleHostname` and the `TZ` value if the site sheet says to.
5. **Create the container and start it:**
   `/usr/local/emhttp/plugins/dynamix.docker.manager/scripts/update_container cliproxyapi`,
   then `docker start cliproxyapi`. Make it start at boot: add the line `cliproxyapi` to
   `/var/lib/docker/unraid-autostart` if it is not there.
6. **Join the tailnet.** `docker logs cliproxyapi` prints a "To authenticate, visit" link:
   give it to the user and wait until they have approved the machine. The tailnet needs MagicDNS
   and HTTPS certificates turned on. Done when the log shows
   `API server started successfully` and `2 clients` (or however many accounts there are), and
   `docker exec cliproxyapi tailscale serve status` shows the `https://` address.

**On another Docker host:** follow `deploy/tailnet/README.md`. It runs a Tailscale sidecar with
compose and does the same steps 1 to 3. Use the existing keys in `config.yaml` there too.

Then run **Verify**, from a client.

## Branch D: add a Claude account

In the panel (`https://<proxy-url>/management.html`, management key), go to **OAuth Login**,
start a Claude login, and give the link to the user. They sign in in a private browser window,
then copy the full address of the `localhost` page it lands on, which will not load. They paste
that address into **Submit Callback URL**. Done when the account is listed under the panel's
auth files and appears on the relay page.

## Branch E: update

- **Server on Unraid:** Docker tab, then "Check for Updates" and "Apply Update", or run
  `update_container cliproxyapi` as in Branch C step 5.
- **Server elsewhere:** `git pull && docker compose pull && docker compose up -d`.
- **Windows client:** run the Branch A installer again.

Accounts, keys and reset times live in the mounted folders and survive all of these.

## Verify

Done when every line holds, checked on the machine that was set up (or on a client, for a server):

- `http://127.0.0.1:8318/` says "via the proxy" and lists every account, each with 5-hour and
  weekly usage. After one Claude Code message, it names the account that answered.
- `~/.claude/settings.json` follows rule 2.
- **Fallback:** with Tailscale off, the page says Claude is using this laptop's claude.ai login,
  and a message still gets an answer. With Tailscale back on, it returns to the proxy within
  about 20 seconds.
- **Panel:** `https://<proxy-url>/management.html` loads and accepts the management key.
- **Server log:** it shows `reset-aware: now using <account> (<reason>)`.
