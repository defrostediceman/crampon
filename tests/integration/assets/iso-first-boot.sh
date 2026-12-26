#!/bin/sh
# Checks a live ISO. In memory it needs nothing but memory. With persistence it
# upgrades the kernel and turns the machine off, and at the next start checks
# that it kept the upgrade while the ISO's own kernel runs.
fail() { echo "CRAMPON-ISO-FAILED: $*" > /dev/console; poweroff; exit 0; }
find / -xdev -type f -exec cat {} + > /dev/null || fail "cannot read every file"
[ "$(stat -c %U:%a /home/operator/settings)" = operator:600 ] || fail "file ownership"
[ "$(hostname)" = crampon-iso ] || fail "hostname $(hostname)"
modprobe dummy || fail "modules of $(uname -r)"
new=$(cat /usr/share/upgrade/release)
[ "$(uname -r)" != "$new" ] || fail "$new is running"
if ! grep -qw crampon.persistent /proc/cmdline; then
	! grep "^/dev/[sv]" /proc/mounts || fail "a drive is in use"
	[ ! -e /var/lib/upgraded ] || fail "it kept a change"
	echo "CRAMPON-ISO-OK memory" > /dev/console
	exit 0
fi
grep -q "^/dev/sd.* /media/root-rw ext4" /proc/mounts || fail "no partition for changes"
if [ -e /var/lib/upgraded ]; then
	[ -d "/lib/modules/$new/kernel" ] || fail "the upgrade is gone"
	echo "CRAMPON-ISO-OK persistent" > /dev/console
	poweroff
	exit 0
fi
apk add --no-network --repositories-file /dev/null /usr/share/upgrade/linux-virt-*.apk > /dev/console 2>&1 || fail "apk add"
touch /var/lib/upgraded
echo "CRAMPON-ISO-UPGRADED" > /dev/console
poweroff
exit 1
