#!/bin/sh
fail() { echo "CRAMPON-FIRST-BOOT-FAILED: $*" > /dev/console; exit 0; }
# grub-mkconfig runs in the guest on kernel upgrades; it must be able to probe
# the root file system the build created.
grub-mkconfig -o /tmp/grub.cfg >/dev/null 2>&1 && grep -q vmlinuz /tmp/grub.cfg || fail grub-mkconfig
# With grow_root, the boot test's enlarged disk (2GiB + 1GiB) leaves a root
# file system well over the 1.5GiB the image was built with.
if command -v growpart >/dev/null; then
	size=$(df -k / | awk 'NR == 2 { print $2 }')
	[ "$size" -gt 2000000 ] || fail "root file system did not grow ($size KiB)"
fi
echo "CRAMPON-FIRST-BOOT-OK" > /dev/console
