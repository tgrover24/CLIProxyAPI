#!/bin/sh
# One-time setup: creates config.yaml with fresh keys, .env, and the data folders.
# Safe to run again: it never overwrites an existing config.yaml or .env.
set -eu
cd "$(dirname "$0")"
mkdir -p auths logs tailscale-state
chmod 700 auths tailscale-state

if [ ! -f .env ]; then
  cp .env.example .env
  chmod 600 .env
  echo "Created .env - put your Tailscale auth key in it."
fi

if [ -f config.yaml ]; then
  echo "config.yaml already exists; leaving it and secrets.txt alone."
  exit 0
fi

mgmt=$(openssl rand -hex 24)
apik="sk-cpa-$(openssl rand -hex 24)"
sed -e "s/__MANAGEMENT_KEY__/$mgmt/" -e "s/__API_KEY__/$apik/" config.example.yaml > config.yaml
chmod 600 config.yaml
umask 077
printf 'Management key (log in to the panel): %s\nAPI key (for Claude Code / clients): %s\n' "$mgmt" "$apik" > secrets.txt
echo "Created config.yaml. Your keys are in secrets.txt."
