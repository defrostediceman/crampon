#!/bin/sh
# Runs at every boot: on the USB drive it installs the system to the NVMe disk,
# and on that disk it checks what arrived. The LUKS passphrase is "crampon".
exec > /dev/ttyS0 2>&1
fail() { echo "CRAMPON-INSTALL-FAILED: $*"; poweroff; exit 0; }
modprobe qemu_fw_cfg
encrypted=$(tr -d '\0' < /sys/firmware/qemu_fw_cfg/by_name/opt/crampon/encrypt/raw 2>/dev/null)
if [ -b /dev/sda ]; then
	echo changed-live > /home/operator/note
	chown operator:operator /home/operator/note
	sha256sum /etc/ssh/ssh_host_ed25519_key.pub > /home/operator/host-key
	if [ -e /etc/kernel-hooks.d/secureboot.conf ]; then export BOOTLOADER=none; fi
	export ERASE_DISKS=/dev/nvme0n1
	if [ -n "$encrypted" ]; then
		# it asks for the passphrase on a terminal, more than once
		while sleep 3; do echo crampon; done | timeout 280 socat - 'EXEC:setup-disk -e -s 0 -m sys /dev/nvme0n1,pty,setsid,ctty,stderr' || fail "setup-disk -e"
	else
		setup-disk -s 0 -m sys /dev/nvme0n1 || fail setup-disk
	fi
	echo CRAMPON-INSTALLED
	poweroff
	exit 0
fi
mount
root=$(awk '$2 == "/" { print $1 }' /proc/mounts)
case "$encrypted:$root" in
	:/dev/nvme0n1p*) ;;
	?*:/dev/mapper/* | ?*:/dev/dm-*) ;;
	*) fail "root is $root" ;;
esac
[ "$(cat /home/operator/note)" = changed-live ] || fail "a change made on the drive is missing"
[ "$(stat -c %U /home/operator/note)" = operator ] || fail "owner"
[ "$(cat /home/operator/first-boot)" = ran ] || fail "first-boot scripts ran again"
grep -q outside /usr/share/crampon-test/file || fail "a configured file is missing"
[ -f /etc/init.d/crampon-first-boot ] || fail "Crampon's services are missing"
rc-service crampon-growroot status > /dev/null || fail "crampon-growroot"
rc-service sshd status > /dev/null || fail sshd
! sha256sum -c -s /home/operator/host-key || fail "it has the drive's SSH host keys"
if [ -e /etc/kernel-hooks.d/secureboot.conf ]; then
	sh /usr/share/upgrade/secure-boot.sh || fail "Secure Boot is off"
	[ "$(stat -c %a /etc/uefi-keys/db.key)" = 600 ] || fail "others can read the signing key"
fi
# Alpine must keep it bootable: install the kernel again, and restart into that.
if [ ! -e /root/kernel-installed ]; then
	touch /root/kernel-installed
	sleep 2 # FAT times are that coarse
	apk update && apk fix --reinstall linux-lts || fail "installing the kernel"
	if [ -e /etc/kernel-hooks.d/secureboot.conf ]; then boot='*.efi'; else boot='initramfs-*'; fi
	find /boot -iname "$boot" -newer /root/kernel-installed | grep . || fail "the kernel's boot files were not rebuilt"
	reboot
	exit 0
fi
echo "CRAMPON-INSTALL-OK $(uname -r)"
poweroff
