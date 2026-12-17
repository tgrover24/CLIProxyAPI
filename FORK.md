# About this fork

This is a fork of [router-for-me/CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI)
with one addition: the `reset-aware` routing strategy. Everything else, including the CPAMC
management panel, is upstream.

**Setting up a server, a laptop, or a new Claude account:** follow
[deploy/SETUP.md](deploy/SETUP.md). It is written so an AI agent can run it.

## reset-aware routing

```yaml
routing:
  strategy: "reset-aware"
  session-affinity: false
```

Each request goes to the Claude account chosen to keep you working without a pause and to
waste as little allowance as possible. Among accounts that are not disabled or rate-limited and
are in the highest priority tier:

1. An account whose 5-hour window is running is used before one whose window is not. The idle
   accounts keep a full window in reserve, ready when the running one hits its limit. (Using
   two accounts at once would start both windows together, and both would run out together.)
2. If several windows are running, the one that ends soonest is used: what is left in it is
   lost when it ends.
3. When no window is running, a new one starts on an account not seen yet (to learn its reset
   times), or else on the account whose weekly window resets soonest, so weekly allowance that
   expires first is used first.
4. Accounts without Claude reset data (other providers) use round-robin.

Reset times come from the `anthropic-ratelimit-unified-5h-reset` and `-7d-reset` headers of
each account's last response. When an account hits a limit it goes into cooldown and traffic
moves to the next account by itself.

The proxy also reads each account's usage from Anthropic's usage endpoint (the one the panel's
Quota Management page uses; it spends no allowance) at startup and every 5 minutes. That covers
accounts that have not answered through the proxy yet, and usage made outside it, such as
claude.ai in a browser or claude-relay's fallback. The reset times are saved in
`reset-aware.state` in the auth folder, so a restart does not forget them. Each time the chosen account changes, the log says which one and why, for example
`reset-aware: now using claude-...json (its 5-hour window is running and ends Thu 03:10)`.

`GET /v1/reset-aware/status` (with the normal API key) reports which account served the last
request, which one the next request goes to and why, and each account's 5-hour and weekly
windows (used percent and reset time). claude-relay shows it at http://127.0.0.1:8318/ and raises
a notification when the account changes.

Leave `session-affinity` off. Every request already goes to the same account, so conversations
keep their prompt cache. With affinity on, a conversation stays on the account it started on:
if that was the one-time probe of a new account, the whole conversation stays there even
after a sooner-resetting account is known.

Code: `sdk/cliproxy/auth/selector_reset_aware.go`, tests next to it.

## claude-relay: proxy when reachable, claude.ai login when not

`deploy/client/relay/` is a small program for each laptop that T3 Code and other Claude Code
apps point at. It sends messages to the proxy while it is reachable and straight to Anthropic on
the laptop's own claude.ai login when it is not, switching per request. See
[deploy/client/relay/README.md](deploy/client/relay/README.md).

## Claude Code launcher with fallback (terminal only)

`deploy/client/` has a `claude` launcher for PowerShell and bash/zsh: it uses the proxy while
it is healthy and your own claude.ai login when it is not. See
[deploy/client/README.md](deploy/client/README.md).

## Keeping up with upstream

```bash
git fetch upstream
git rebase upstream/main      # on branch reset-aware-routing
go test ./sdk/cliproxy/... ./internal/api/handlers/management/
CGO_ENABLED=0 go build -o cli-proxy-api.exe ./cmd/server
```

## Publishing the Docker image

The image is on Docker Hub as `tgrover24/cliproxyapi` (amd64 and arm64). After a rebase or a
change, from the repository root:

```bash
docker login -u tgrover24
C=$(git rev-parse --short HEAD); B=$(git describe --tags --abbrev=0 --match 'v[0-9]*')
docker buildx build --platform linux/amd64,linux/arm64 \
  --build-arg VERSION="$B-reset-aware" --build-arg COMMIT="$C" \
  --build-arg BUILD_DATE="$(date -u +%Y-%m-%dT%H:%M:%SZ)" \
  -t tgrover24/cliproxyapi:latest -t tgrover24/cliproxyapi:reset-aware \
  -t tgrover24/cliproxyapi:"$B-reset-aware" -t tgrover24/cliproxyapi:sha-"$C" --push .
```

## Running on a server

`deploy/tailnet/` runs the proxy in Docker with a Tailscale container in front, so it is
reachable only over your tailnet. See [deploy/tailnet/README.md](deploy/tailnet/README.md).
