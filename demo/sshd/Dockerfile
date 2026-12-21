# SSH server for the demo: WP-CLI's Alpine image plus OpenSSH. The login user
# has UID 33 like the web server, so it can read and write the site's files.
#
# wpbanner is the same account under another name, with zsh as its shell.
# Its .zshenv, which zsh reads for every command, prints a banner on stdout
# and stderr, as many shared hosts do. wp-agent must audit it like wpuser.
# Pinned like the cli service in ../docker-compose.yml: keep the two in step.
FROM wordpress:cli-3.0.1-php8.3@sha256:50ab25a2d8495c847057edad73787e26b8246c984d238090efe0cc001e93897c

USER root
RUN apk add --no-cache openssh-server zsh \
    && { deluser xfs 2>/dev/null || true; } \
    && adduser -D -u 33 -h /home/wpuser -s /bin/sh wpuser \
    && sed -i 's/^wpuser:!/wpuser:*/' /etc/shadow \
    && echo 'wpbanner:x:33:33:wpuser with a login banner:/home/wpbanner:/bin/zsh' >> /etc/passwd \
    && sed -n 's/^wpuser:/wpbanner:/p' /etc/shadow > /tmp/shadow-entry \
    && cat /tmp/shadow-entry >> /etc/shadow && rm /tmp/shadow-entry \
    && mkdir -p /etc/ssh/authorized_keys /home/wpbanner

COPY --chown=33:33 zshenv /home/wpbanner/.zshenv
COPY sshd_config /etc/ssh/sshd_config
COPY entrypoint.sh /entrypoint.sh
RUN chmod +x /entrypoint.sh

EXPOSE 22
ENTRYPOINT ["/entrypoint.sh"]
