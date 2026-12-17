# Claude Code launcher with fallback

> Using T3 Code, the desktop app or an IDE extension? Use [claude-relay](relay/README.md)
> instead: it works for every app and also switches in the middle of a session. These
> launchers only cover typing `claude` in a terminal.

With these, typing `claude` in a terminal checks the proxy first (3 seconds at most):

- Proxy healthy (reachable and at least one Claude account signed in): Claude Code runs through
  it, and you see `claude: using the proxy at ...`.
- Proxy unreachable, wrong key or no Claude account: Claude Code runs with your own claude.ai
  login, and you see `claude: proxy not reachable, using your claude.ai login`.

The fallback needs a saved claude.ai login on that machine. Check with `claude auth status`
(`"authMethod": "claude.ai"`); if it is missing, run `claude auth login` once.

Do not also put `ANTHROPIC_BASE_URL` or `ANTHROPIC_AUTH_TOKEN` in `~/.claude/settings.json`:
settings always win, so Claude Code would keep trying the proxy when it is down.

## Install

1. Copy `cliproxy.example` to `~/.cliproxy` (Windows: `C:\Users\<you>\.cliproxy`) and fill in
   the proxy address and the "API key" line from `secrets.txt` on the proxy machine.
2. Then, by shell:

   | Shell | Copy | Add this line to |
   |---|---|---|
   | PowerShell (Windows) | `claude-fallback.ps1` to `$HOME\.cliproxy-claude.ps1` | `$PROFILE`: `. "$HOME\.cliproxy-claude.ps1"` |
   | bash or zsh (Mac, Linux, Git Bash) | `claude-fallback.sh` to `~/.cliproxy-claude.sh` | `~/.bashrc` or `~/.zshrc`: `. ~/.cliproxy-claude.sh` |

3. Open a new terminal and run `claude`. The first line says which way it went.

## If the proxy goes down in the middle of a session

The choice is made when Claude Code starts, so a running session keeps trying the proxy. Quit
it (Ctrl+C twice), then run `claude --continue`: the launcher sees the proxy is down and the
same conversation carries on with your claude.ai login. The conversation is stored on your
machine, not on the proxy, so nothing is lost.

## Other controls

| What | How |
|---|---|
| Skip the proxy for one run | PowerShell: `$env:CLIPROXY_OFF='1'; claude` - bash: `CLIPROXY_OFF=1 claude` |
| Point at a different proxy | Change `CLIPROXY_URL` in `~/.cliproxy` |
| Turn the launcher off | Remove the line from `$PROFILE` or `~/.bashrc` / `~/.zshrc` |

## Limits

- Only terminals use the launcher. Apps that start Claude Code themselves (the desktop app,
  IDE extensions, T3 Code) use the claude.ai login unless you configure the proxy in them.
- A proxy that is up but slower than 3 seconds to answer counts as down.
