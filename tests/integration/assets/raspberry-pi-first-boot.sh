#!/bin/sh
# Upgrade what starts the Raspberry Pi as an administrator would, restart, and
# check what came up; see upgrade-first-boot.sh. The image has no serial console,
# so the report goes to the boot partition.
say() { echo "$*" >> /boot/report.txt; }
fail() { say "CRAMPON-PI-FAILED: $*"; dmesg | tail -n 40 >> /boot/report.txt; rc-status -a >> /boot/report.txt; poweroff; exit 0; }
dir=/usr/share/upgrade new=$(cat /usr/share/upgrade/release)
[ "$(cat /sys/class/block/mmcblk0/size 2> /dev/null || cat /sys/class/block/mmcblk1/size)" = 8388608 ] || fail "SD card"
[ "$(df -m / | awk 'NR == 2 { print $2 }')" -gt 3000 ] || fail "the root file system did not grow"
rc-service -q swclock status || fail "swclock"
if [ -e /var/lib/upgraded ]; then
	[ "$(uname -r)" = "$new" ] || fail "running $(uname -r), not $new"
	sha256sum /boot/u-boot.bin | grep -q "^$(cat $dir/u-boot)" || fail "U-Boot is not the new one"
	sha256sum /boot/start4.elf | grep -q "^$(cat $dir/firmware)" || fail "the firmware is not the new one"
	grep -q '^kernel=u-boot.bin$' /boot/config.txt || fail "config.txt"
	modprobe dummy || fail "modules of $new"
	loader=uki # GRUB adds BOOT_IMAGE
	! grep -q BOOT_IMAGE= /proc/cmdline || loader=grub
	say "CRAMPON-PI-OK $loader $new $(tr -d '\0' < /proc/device-tree/model)"
	poweroff
	exit 0
fi
[ "$(uname -r)" != "$new" ] || fail "$new is already running"
say "CRAMPON-PI-UPGRADING $(uname -r) to $new: $(cat /proc/cmdline)"
out=$(apk add --no-network --repositories-file /dev/null $dir/*.apk 2>&1) || fail "apk add: $out"
say "$out"
touch /var/lib/upgraded
sync
reboot
exit 1
