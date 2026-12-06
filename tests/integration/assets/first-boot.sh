#!/bin/sh
# grub-mkconfig runs in the guest on kernel upgrades; it must be able to probe
# the root file system the build created.
if grub-mkconfig -o /tmp/grub.cfg >/dev/null 2>&1 && grep -q vmlinuz /tmp/grub.cfg; then
	echo "CRAMPON-FIRST-BOOT-OK" > /dev/console
else
	echo "CRAMPON-FIRST-BOOT-FAILED: grub-mkconfig" > /dev/console
fi
