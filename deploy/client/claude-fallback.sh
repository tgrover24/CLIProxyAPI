# Starts Claude Code through your CLIProxyAPI proxy when the proxy is healthy, and with your
# own claude.ai login when it is not. Works in bash and zsh. Install: copy this file to
# ~/.cliproxy-claude.sh, put the proxy address and key in ~/.cliproxy, and add this line to
# ~/.bashrc or ~/.zshrc:
#   . ~/.cliproxy-claude.sh
# Run CLIPROXY_OFF=1 claude to skip the proxy once. CLIPROXY_CONFIG reads another settings file.

claude() {
  _cpa_cfg="${CLIPROXY_CONFIG:-$HOME/.cliproxy}"
  _cpa_url=""
  _cpa_key=""
  if [ -f "$_cpa_cfg" ]; then
    _cpa_url=$(sed -n 's/^[[:space:]]*CLIPROXY_URL[[:space:]]*=[[:space:]]*//p' "$_cpa_cfg" | tr -d '\r' | tail -n 1)
    _cpa_key=$(sed -n 's/^[[:space:]]*CLIPROXY_KEY[[:space:]]*=[[:space:]]*//p' "$_cpa_cfg" | tr -d '\r' | tail -n 1)
  fi
  _cpa_url=${_cpa_url%/}

  # Healthy means reachable within 3 seconds and serving at least one Claude model,
  # which it only does while a Claude account is signed in.
  if [ "${CLIPROXY_OFF:-}" != 1 ] && [ -n "$_cpa_url" ] && [ -n "$_cpa_key" ] &&
    curl -fsS --max-time 3 -H "x-api-key: $_cpa_key" "$_cpa_url/v1/models" 2>/dev/null | grep -q '"claude-'; then
    printf 'claude: using the proxy at %s\n' "$_cpa_url" >&2
    ANTHROPIC_BASE_URL="$_cpa_url" ANTHROPIC_AUTH_TOKEN="$_cpa_key" command claude "$@"
  else
    if [ "${CLIPROXY_OFF:-}" = 1 ]; then
      printf 'claude: proxy turned off (CLIPROXY_OFF), using your claude.ai login\n' >&2
    elif [ -n "$_cpa_url" ]; then
      printf 'claude: proxy not reachable, using your claude.ai login\n' >&2
    fi
    env -u ANTHROPIC_BASE_URL -u ANTHROPIC_AUTH_TOKEN claude "$@"
  fi
}
