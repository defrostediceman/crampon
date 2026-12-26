#!/bin/sh
# Crampon: starts a live ISO. The root file system is copied into memory, so the
# ISO can be removed. Changes go to memory too or, with crampon.persistent, to
# a partition labelled crampon-data.
label=@LABEL@
export PATH=/usr/bin:/bin:/usr/sbin:/sbin
/bin/busybox mkdir -p /usr/bin /usr/sbin /proc /sys /dev /iso /image /media/root-ro /media/root-rw /sysroot
/bin/busybox --install -s
mount -t proc -o nosuid,nodev,noexec proc /proc
mount -t sysfs -o nosuid,nodev,noexec sysfs /sys
mount -t devtmpfs -o nosuid,mode=0755 devtmpfs /dev
ln -sf /proc/mounts /etc/mtab

say() { echo "Crampon: $*"; }
fail() {
	say "$*. This is a recovery shell; 'reboot -f' restarts." >&2
	exec setsid sh -c 'exec sh </dev/console >/dev/console 2>&1'
}

# find prints the device with file system label $1, trying $2 times: each loads
# drivers, and gives up five seconds after the last new device, or after ten.
find() {
	for i in $(seq "$2"); do
		timeout 10 nlplug-findfs -p /sbin/mdev "LABEL=$1" >/dev/null 2>&1 && break
	done
	findfs "LABEL=$1"
}

# persist mounts a crampon-data partition at /media/root-rw: the one on the
# drive that holds the ISO, or on another drive, or a new one in the free space
# of the ISO's. A new one is bootable with type da until it is formatted, so that
# the next start can finish what a power cut stopped.
persist() {
	disk=$(readlink -f "/sys/class/block/${iso#/dev/}")
	# A drive's ISO is found as its first partition, which starts at 0.
	[ "$(cat "$disk/start" 2>/dev/null)" != 0 ] || disk=${disk%/*}
	drive=/dev/${disk##*/}
	unfinished() { sfdisk -d "$drive" | sed -n 's/ *:.*type=da, bootable$//p'; }
	data=$(blkid "$drive"?* 2>/dev/null | sed -n 's/:.* LABEL="crampon-data".*//p' | head -n 1)
	[ -n "$data" ] || data=$(find crampon-data 1) || {
		ls "$disk"/*/partition >/dev/null 2>&1 && [ "$(cat "$disk/ro")" = 0 ] ||
			{ say "no partition is labelled crampon-data, and $drive cannot get one"; return 1; }
		say "making the crampon-data partition on $drive, which can take minutes"
		data=$(unfinished)
		if [ -z "$data" ]; then
			echo 'type=da, bootable' | sfdisk -q --append "$drive"
			data=$(unfinished)
			[ -n "$data" ] || { say "$drive has no room for the partition"; return 1; }
		elif [ -n "$(blkid "$data")" ]; then
			say "$data looks unfinished, but holds something: it is left alone"
			return 1
		fi
		mkfs.ext4 -q -F -L crampon-data "$data" &&
			sfdisk -q --no-tell-kernel --part-type "$drive" "${data##*[!0-9]}" 83 || return 1
	}
	e2fsck -p "$data"
	[ $? -lt 4 ] || { say "$data is damaged: start in memory, and repair it with e2fsck $data"; return 1; }
	say "keeping changes on $data"
	mount -t ext4 "$data" /media/root-rw
}

modprobe -a loop squashfs overlay isofs ext4 simpledrm 2>/dev/null
iso=$(find "$label" 12) || fail "cannot find the ISO, labelled $label"
mount -t iso9660 -o ro "$iso" /iso || fail "cannot mount $iso"
need=$(($(stat -c %s /iso/ROOTFS.SFS) / 1024))
free=$(awk '$1 == "MemAvailable:" { print $2 }' /proc/meminfo)
[ "$free" -gt $((need + 131072)) ] || fail "the system needs $((need / 1024 + 128)) MiB of free memory, and has $((free / 1024))"
say "copying the system into memory ($((need / 1024)) MiB)"
mount -t tmpfs -o "size=$((need + 1024))k" image /image
cp /iso/ROOTFS.SFS /image/ || fail "cannot read the ISO on $iso"
umount /iso
mount -t squashfs -o ro,loop /image/ROOTFS.SFS /media/root-ro || fail "the system on $iso is damaged"
umount -l /image # the loop device keeps the file

layer=
if grep -qw crampon.persistent /proc/cmdline; then
	# An overlay holds the changes to one lower layer: each build has its own.
	if persist; then layer=/$label; else
		say "WARNING: changes will be LOST at shutdown"
		sleep 10
	fi
fi
[ -n "$layer" ] || mount -t tmpfs -o mode=0755 root-rw /media/root-rw || fail "cannot make a file system in memory"
rw=/media/root-rw$layer
rm -rf "$rw/work" # overlayfs makes it again, which a full partition needs room for
sync
mkdir -p "$rw/root" "$rw/work"
mount -t overlay -o "lowerdir=/media/root-ro,upperdir=$rw/root,workdir=$rw/work" root /sysroot || fail "cannot put the writable layer over the system"

# After an apk upgrade brought another kernel, the ISO's still starts.
modules=/lib/modules/$(uname -r)
if ! [ -d "/sysroot$modules/kernel" ]; then
	mkdir -p "/sysroot$modules"
	mount -o bind "/media/root-ro$modules" "/sysroot$modules"
fi
for d in media/root-ro media/root-rw proc sys dev; do
	mkdir -p "/sysroot/$d"
	mount -o move "/$d" "/sysroot/$d"
done
exec switch_root /sysroot /sbin/init
