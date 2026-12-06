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
echo "crampon build checks passed"
