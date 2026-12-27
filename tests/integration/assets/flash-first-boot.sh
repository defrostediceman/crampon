#!/bin/sh
fail() { { echo "CRAMPON-FLASH-FAILED: $*"; cat /tmp/out; } > /dev/console; poweroff; exit 0; }
# $1 is what crampon must say; the rest is its arguments
expect() {
	want=$1; shift
	crampon flash "$@" /tmp/image > /tmp/out 2>&1
	grep -q "$want" /tmp/out || fail "no \"$want\" from crampon flash $*"
}
# a drive with these options of scsi_debug
plug() {
	modprobe scsi_debug removable=1 "$@" || fail "scsi_debug $*"
	sleep 2
	drive=$(basename "$(ls -d /sys/bus/pseudo/drivers/scsi_debug/adapter0/host*/target*/*/block/*)")
}
mkdir -p /tmp/image /mnt
truncate -s 90M /tmp/image/disk.raw
echo 'start=2048, type=83' | sfdisk -q /tmp/image/disk.raw
dd if=/dev/urandom of=/tmp/image/disk.raw bs=1M seek=60 count=30 conv=notrunc 2>/dev/null
sum=$(sha256sum /tmp/image/disk.raw | cut -d' ' -f1)
echo "{\"effective\":{\"format\":\"raw\",\"architecture\":\"x86_64\"},\"image\":{\"file\":\"disk.raw\",\"sha256\":\"$sum\"}}" > /tmp/image/manifest.json

root=$(basename "$(readlink -f /sys/class/block/"$(basename "$(findfs "$(awk '$2 == "/" {print $1}' /etc/fstab)")")"/..)")
expect "no such USB drive" --yes --drive "$root"
plug dev_size_mb=100
echo wrong | crampon flash /tmp/image > /tmp/out 2>&1 && fail "took a wrong name"
echo "$drive" | crampon flash /tmp/image > /tmp/out 2>&1 || fail "asking first"
grep -q "^$drive holds" /tmp/out || fail "named another drive at the end"
dd if="/dev/$drive" bs=1M count=90 2>/dev/null | sha256sum | grep -q "^$sum" || fail "the drive holds something else"
[ -b "/dev/${drive}1" ] || fail "the new partition did not appear"
mkfs.ext4 -q "/dev/${drive}1" && mount "/dev/${drive}1" /mnt || fail mount
expect "in use: unmount" --yes --drive "$drive"
umount /mnt
expect "read back to check" --yes --drive "/dev/$drive"
sed -i 's/"sha256":"./"sha256":"x/' /tmp/image/manifest.json
expect "nothing was written" --yes --drive "$drive"
sed -i 's/"sha256":"x/"sha256":"'"$(echo "$sum" | cut -c1)"'/' /tmp/image/manifest.json
# another drive takes the name while crampon asks
{ sleep 2; rmmod scsi_debug; plug dev_size_mb=100; echo "$drive"; } | crampon flash /tmp/image > /tmp/out 2>&1
grep -q "is another drive now" /tmp/out || fail "wrote to a drive that was swapped"
rmmod scsi_debug
# one that says it has 1 GB, and overwrites its start after 50 MB
plug dev_size_mb=50 virtual_gb=1
expect "smaller than it says" --yes --drive "$drive"
echo CRAMPON-FLASH-OK > /dev/console
