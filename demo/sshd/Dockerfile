# SSH server for the demo: WP-CLI's Alpine image plus OpenSSH. The login user
# has UID 33 like the web server, so it can read and write the site's files.
FROM wordpress:cli

USER root
RUN apk add --no-cache openssh-server \
    && { deluser xfs 2>/dev/null || true; } \
    && adduser -D -u 33 -h /home/wpuser -s /bin/sh wpuser \
    && sed -i 's/^wpuser:!/wpuser:*/' /etc/shadow \
    && mkdir -p /etc/ssh/authorized_keys

COPY sshd_config /etc/ssh/sshd_config
COPY entrypoint.sh /entrypoint.sh
RUN chmod +x /entrypoint.sh

EXPOSE 22
ENTRYPOINT ["/entrypoint.sh"]
