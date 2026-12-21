#!/usr/bin/env bash
# Creates a key pair, a host key and a client config in demo/.ssh (git-ignored).
# Everything stays inside that directory: the user's own ~/.ssh is never read
# or changed, because the config is used with `ssh -F demo/.ssh/config`.
set -euo pipefail

dir="$(cd "$(dirname "$0")" && pwd)/.ssh"
mkdir -p "$dir"
chmod 700 "$dir"

[ -f "$dir/id_ed25519" ] || ssh-keygen -q -t ed25519 -N '' -C 'wp-agent-demo' -f "$dir/id_ed25519"
[ -f "$dir/ssh_host_ed25519_key" ] || ssh-keygen -q -t ed25519 -N '' -C 'wp-agent-demo-host' -f "$dir/ssh_host_ed25519_key"

cp "$dir/id_ed25519.pub" "$dir/authorized_keys"
chmod 644 "$dir/authorized_keys"

printf '[127.0.0.1]:2222 %s\n' "$(cut -d' ' -f1,2 "$dir/ssh_host_ed25519_key.pub")" >"$dir/known_hosts"

cat >"$dir/config" <<CONF
Host wp-agent-demo
  HostName 127.0.0.1
  Port 2222
  User wpuser
  IdentityFile "$dir/id_ed25519"
  IdentitiesOnly yes
  UserKnownHostsFile "$dir/known_hosts"
  GlobalKnownHostsFile /dev/null
  StrictHostKeyChecking yes
  BatchMode yes
CONF
