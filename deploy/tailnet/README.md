# Run on a server, reachable over your tailnet

This runs the proxy in Docker on any Linux server with Docker and Docker Compose. A small
Tailscale container next to it gives it its own tailnet name with HTTPS, for example
`https://cliproxy.your-tailnet.ts.net`. Nothing is opened on the server's own network, and the
server does not need Tailscale installed.

## First start

1. On the server, get the code:
   ```sh
   git clone -b reset-aware-routing https://github.com/tgrover24/CLIProxyAPI.git
   cd CLIProxyAPI/deploy/tailnet
   sh setup.sh
   ```
   This makes `config.yaml` with two new keys, and saves them in `secrets.txt`.
2. Make a Tailscale auth key at https://login.tailscale.com/admin/settings/keys and put it in
   `.env` after `TS_AUTHKEY=`. Set `TZ` to your time zone while you are there.
3. Start it. This pulls the image from Docker Hub (`tgrover24/cliproxyapi`, built for amd64
   and arm64):
   ```sh
   docker compose up -d
   ```
4. Open `https://cliproxy.<your-tailnet>.ts.net/management.html` from any tailnet device and log
   in with the management key from `secrets.txt`. The first page load can take a minute while
   Tailscale gets the HTTPS certificate.

## Add your Claude accounts

In the panel, open **OAuth Login** and start a Claude login. Open the link in a private browser
window and sign in. Claude then sends you to a `localhost` page that will not load: copy that
page's full address from the address bar, paste it back into the panel, and submit. Do this once
per account, in a fresh private window each time so you do not sign in to the same account twice.

To move accounts you already signed in to elsewhere, copy their `.json` files into `auths/`.
The proxy picks them up without a restart.

## Point Claude Code at it

Install [claude-relay](../client/relay/README.md) on each laptop: T3 Code and other Claude Code
apps then use the proxy while it is reachable and fall back to your own claude.ai login when it
is not. Put the
proxy address (`https://cliproxy.<your-tailnet>.ts.net`) and the API key from `secrets.txt` in
`~/.cliproxy`.

## Everyday commands

| What | Command |
|---|---|
| See logs | `docker compose logs -f cliproxy` |
| See which account is in use | On a laptop with claude-relay: http://127.0.0.1:8318/. On the server: `docker compose logs cliproxy \| grep "reset-aware: now using"` |
| Restart | `docker compose restart` |
| Stop | `docker compose down` |
| Update | `git pull && docker compose pull && docker compose up -d` |
| Build from source instead | `docker compose -f docker-compose.yml -f docker-compose.build.yml up -d --build` |

## What is kept on the server

| Path | Holds | Back it up? |
|---|---|---|
| `config.yaml` | Settings and the hashed management key | Yes |
| `secrets.txt` | The two keys in plain text | Keep it private |
| `auths/` | Your Claude account logins, and `reset-aware.state` (each account's last known reset times) | Yes, and keep it private |
| `tailscale-state/` | The tailnet login of the `cliproxy` machine | Optional |
| `.env` | Tailscale auth key, machine name, time zone | Optional |

None of these are committed to git (see `.gitignore`).

## Limits

- The Tailscale auth key is only used on the first start. If you delete `tailscale-state/`, you
  need a new key.
- Your tailnet needs HTTPS certificates turned on (Admin console, DNS, HTTPS Certificates).
- The Tailscale container runs in userspace mode, which is enough for Serve. It cannot reach
  other tailnet machines on the proxy's behalf, and it does not need to.
