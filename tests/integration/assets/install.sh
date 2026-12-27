#!/bin/sh
# Runs at every boot: on the USB drive it installs the system to the NVMe disk,
# and on that disk it checks what arrived, upgrades Alpine 3.24 to 3.25 and
# checks again. The LUKS passphrase is "crampon".
exec > /dev/ttyS0 2>&1
fail() { echo "CRAMPON-INSTALL-FAILED: $*"; poweroff; exit 0; }
modprobe qemu_fw_cfg
options=$(tr -d '\0' < /sys/firmware/qemu_fw_cfg/by_name/opt/crampon/options/raw 2>/dev/null)
if [ -b /dev/sda ]; then
	echo changed-live > /home/operator/note
	chown operator:operator /home/operator/note
	sha256sum /etc/ssh/ssh_host_ed25519_key.pub > /home/operator/host-key
	# setup-disk of Alpine 3.24 finds a serial console only if run on one
	if [ -e /etc/kernel-hooks.d/secureboot.conf ]; then export BOOTLOADER=none; else export KERNELOPTS="quiet console=ttyS0,115200"; fi
	export ERASE_DISKS=/dev/nvme0n1
	if [ -n "$options" ]; then
		# it asks for the passphrase on a terminal, more than once
		while sleep 3; do echo crampon; done | timeout 280 socat - "EXEC:setup-disk $options -m sys /dev/nvme0n1,pty,setsid,ctty,stderr" || fail "setup-disk $options"
	else
		setup-disk -m sys /dev/nvme0n1 || fail setup-disk
	fi
	echo CRAMPON-INSTALLED
	poweroff
	exit 0
fi
mount
root=$(awk '$2 == "/" { print $1 }' /proc/mounts)
if [ -n "$options" ]; then
	blkid /dev/nvme0n1p* | grep -q crypto_LUKS || fail "no LUKS partition"
	case $root in /dev/nvme*) fail "root is $root" ;; esac
else
	case $root in /dev/nvme0n1p*) ;; *) fail "root is $root" ;; esac
fi
cat /proc/swaps
[ -z "$options" ] || ! grep nvme /proc/swaps || fail "swap is not encrypted"
[ "$(cat /home/operator/note)" = changed-live ] || fail "a change made on the drive is missing"
[ "$(stat -c %U /home/operator/note)" = operator ] || fail "owner"
[ "$(cat /home/operator/first-boot)" = ran ] || fail "first-boot scripts ran again"
grep -q outside /usr/share/crampon-test/file || fail "a configured file is missing"
[ -s /data/keeper/.ssh/authorized_keys ] || fail "a home outside /home is missing"
[ -f /etc/init.d/crampon-first-boot ] || fail "Crampon's services are missing"
rc-service crampon-growroot status > /dev/null || fail "crampon-growroot"
rc-service sshd status > /dev/null || fail sshd
! sha256sum -c -s /home/operator/host-key || fail "it has the drive's SSH host keys"
if [ -e /etc/kernel-hooks.d/secureboot.conf ]; then
	sh /usr/share/upgrade/secure-boot.sh || fail "Secure Boot is off"
	[ "$(stat -c %a /etc/uefi-keys/db.key)" = 600 ] || fail "others can read the signing key"
fi
# Alpine must keep it bootable: move to its next release, with a newer kernel,
# and restart into that.
old=$(cat /root/upgraded-from 2> /dev/null)
if [ -z "$old" ] && grep -q '^3\.24' /etc/alpine-release; then
	uname -r > /root/upgraded-from
	# another FAT file system is not where the kernel goes
	sed -i '1i UUID=1234-5678 /media/data vfat noauto 0 0' /etc/fstab
	sed -i 's/v3\.24/v3.25/' /etc/apk/repositories
	apk update || fail "apk update"
	# a second try finishes what a dropped download broke off
	apk upgrade --available || apk upgrade --available || fail "apk upgrade"
	reboot
	exit 0
fi
[ "$(uname -r)" != "$old" ] || fail "still running $old"
! grep -q '^3\.24' /etc/alpine-release || fail "Alpine $(cat /etc/alpine-release)"
modprobe dummy || fail "modules of $(uname -r)"
echo "CRAMPON-INSTALL-OK ${old:+$old to }$(uname -r)"
poweroff
