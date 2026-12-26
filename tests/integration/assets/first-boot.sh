#!/bin/sh
fail() { echo "CRAMPON-FIRST-BOOT-FAILED: $*" > /dev/console; exit 0; }
# grub-mkconfig runs in the guest on kernel upgrades; it must be able to probe
# the root file system the build created.
if ! grub-mkconfig -o /tmp/grub.cfg >/dev/null 2>&1 || ! grep -q vmlinuz /tmp/grub.cfg; then
	fail grub-mkconfig
fi
# GRUB's package trigger is only disabled during the build.
[ ! -e /etc/update-grub.conf ] || fail "update-grub trigger left disabled"
# The configured name server, written after the build hooks.
grep -q 'nameserver 10.0.2.3' /etc/resolv.conf || fail "resolv.conf"
[ "$(cat /sys/class/net/lan0/address 2>/dev/null)" = '52:54:00:12:34:56' ] || fail "network interface MAC binding"
ip -4 addr show lan0 | grep -q 'inet 10.0.2.15/24' && ip -4 route | grep -q '^default via 10.0.2.2 dev lan0' || fail "static IPv4"
ip -6 addr show lan0 | grep -q 'inet6 fd00:6372::15/64' && ip -6 route | grep -q '^default via fe80::2 dev lan0' || fail "static IPv6"
grep -q 'nameserver fd00:6372::3' /etc/resolv.conf || fail "IPv6 name server"
# With grow_root, the boot test's enlarged disk (2GiB + 1GiB) leaves a root
# file system well over the 1.5GiB the image was built with.
if command -v growpart >/dev/null; then
	size=$(df -k / | awk 'NR == 2 { print $2 }')
	[ "$size" -gt 2000000 ] || fail "root file system did not grow ($size KiB)"
fi
# The hypervisor's power button shuts the image down.
rc-service acpid status >/dev/null 2>&1 || fail acpid
# With no credentials passed, nothing changes.
if [ -e /etc/init.d/crampon-credentials ]; then
	rc-service crampon-credentials status >/dev/null 2>&1 || fail "credentials service"
	# Without system.hostname, the credentials service sets the image name.
	# An upgrade of Alpine's own package would bring a missing file back.
	[ -e /etc/hostname ] || fail "no /etc/hostname"
	if [ -s /etc/hostname ]; then [ "$(hostname)" = "$(cat /etc/hostname)" ]; else [ "$(hostname)" = crampon-full ]; fi || fail hostname
fi
echo "CRAMPON-FIRST-BOOT-OK" > /dev/console
