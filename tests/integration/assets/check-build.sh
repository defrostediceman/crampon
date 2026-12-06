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
grep -q 'nameserver 10.0.2.3' /etc/resolv.conf
# A file written through a symlinked directory lands at the link's target.
test -L /var/spool/cron/crontabs
test "$(cat /etc/crontabs/operator)" = "0 3 * * * true"
# Modes do not depend on the umask of whoever ran the build.
test "$(stat -c %a /etc/resolv.conf)" = 644
test "$(stat -c %a /home/operator/.config/app)" = 755
echo "crampon build checks passed"
