#!/bin/sh
# Upgrade the kernel as an administrator would, restart, and check what came
# up. Crampon runs a first-boot script again at the next boot if it fails, so
# exiting 1 after asking for the restart brings this script back afterwards.
fail() { echo "CRAMPON-UPGRADE-FAILED: $*" > /dev/console; poweroff; exit 0; }
new=$(cat /usr/share/upgrade/release)
if [ -e /var/lib/upgraded ]; then
	[ "$(uname -r)" = "$new" ] || fail "running $(uname -r), not $new"
	# an image with a signing key boots only what the key signed
	if [ -e /etc/uefi-keys/db.key ]; then
		sh /usr/share/upgrade/secure-boot.sh || fail "Secure Boot is off"
		[ "$(stat -c %U:%a /etc/uefi-keys/db.key)" = root:600 ] || fail "others can read the signing key"
	fi
	# the modules on the disk are the running kernel's
	modprobe dummy || fail "modules of $new"
	# only systemd's stub, in a UKI, sets this variable
	mountpoint -q /sys/firmware/efi/efivars || mount -t efivarfs efivarfs /sys/firmware/efi/efivars
	loader=grub
	[ ! -e /sys/firmware/efi/efivars/StubInfo-4a67b082-0a4c-41cf-b6c7-440b29bb8c4f ] || loader=uki
	if [ -e /etc/uefi-keys/db.key ]; then loader="signed $loader"; fi
	echo "CRAMPON-UPGRADE-OK $loader $new" > /dev/console
	exit 0
fi
[ "$(uname -r)" != "$new" ] || fail "$new is already running"
apk add --no-network --repositories-file /dev/null /usr/share/upgrade/linux-virt-*.apk > /dev/console 2>&1 || fail "apk add"
touch /var/lib/upgraded
sync
reboot
exit 1
