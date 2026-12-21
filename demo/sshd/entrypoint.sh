#!/bin/sh
# Installs the keys mounted from demo/.ssh with the ownership sshd insists on.
set -eu
install -m 600 -o root -g root /keys/ssh_host_ed25519_key /etc/ssh/ssh_host_ed25519_key
install -m 644 -o root -g root /keys/authorized_keys /etc/ssh/authorized_keys/wpuser
install -m 644 -o root -g root /keys/authorized_keys /etc/ssh/authorized_keys/wpbanner
exec /usr/sbin/sshd -D -e
