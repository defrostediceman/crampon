#!/bin/sh
# Build hook: assert what Crampon configured, from inside the guest chroot.
set -eu
test "$(stat -c %U:%G /home/operator)" = operator:operator
# The user's own group is its primary group, not also a supplementary one.
grep -qx 'operator:x:1000:' /etc/group
test "$(stat -c %U:%a /home/operator/.config/app/settings)" = operator:600
test "$(stat -c %U:%a /home/operator/.ssh/authorized_keys)" = operator:600
grep -q '^Include /etc/ssh/sshd_config.d/\*.conf' /etc/ssh/sshd_config
test -L /etc/runlevels/default/sshd
test -L /etc/runlevels/default/crampon-first-boot
test "$(cat /etc/timezone)" = Europe/London
# Hooks keep the build host's resolver; network.dns is written after them.
grep -q '### created by alpine-make-vm-image ###' /etc/resolv.conf
# A file written through a symlinked directory lands at the link's target.
test -L /var/spool/cron/crontabs
test "$(cat /etc/crontabs/operator)" = "0 3 * * * true"
# Modes do not depend on the umask of whoever ran the build.
test "$(stat -c %a /etc/resolv.conf)" = 644
test "$(stat -c %a /home/operator/.config/app)" = 755
# A hook can install packages: apk works in the chroot, with or without the
# package cache, and GRUB's trigger does not fail it.
apk add -q --no-progress jq
apk del -q --no-progress jq
# nginx is the other repository's, which apk upgrade will go on using.
apk policy nginx | grep -A3 "^  $(nginx -v 2>&1 | cut -d/ -f2)-r" | grep -q https://nginx.org/packages/alpine
test -f /etc/apk/keys/nginx_signing.rsa.pub
echo "crampon build checks passed"
