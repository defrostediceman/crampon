#!/bin/sh
# In the QEMU container of `just raspberry-pi-test`: start the SD card
# /work/$1.raw in an emulated Raspberry Pi $1 (3b or 4b), until its first-boot
# script reports. QEMU does not run a Raspberry Pi's own firmware, so this does
# what that does: read config.txt, and start the file it names with the model's
# device tree. $2 is the boot loader the image must have booted with.
set -eu
model=$1 loader=$2
case $model in
	3b) dtb=bcm2710-rpi-3-b.dtb memory=1G ;;
	4b) dtb=bcm2711-rpi-4-b.dtb memory=2G ;;
esac
cd /tmp
sd=/work/$model.raw
start=$(sfdisk -d $sd | sed -n 's/^[^ ]*1 : start= *\([0-9]*\),.*type=c, bootable$/\1/p')
[ -n "$start" ] || { echo "no bootable FAT partition in an MBR"; exit 1; }
partition=$sd@@$((start * 512))
for boot in 1 2; do # -no-reboot ends QEMU where the machine would restart
	for file in config.txt start.elf fixup.dat start4.elf fixup4.dat bootcode.bin "$dtb"; do
		mcopy -n -o -i "$partition" "::/$file" . || { echo "no $file on the boot partition"; exit 1; }
	done
	kernel=$(sed -n 's/^kernel=//p' config.txt)
	mcopy -n -o -i "$partition" "::/$kernel" .
	echo "== $model, boot $boot: $kernel, $(sha256sum < "$kernel")" >> serial
	timeout 900 qemu-system-aarch64 -M "raspi$model" -m $memory -smp 4 -display none -monitor none -no-reboot \
		-serial file:out -kernel "$kernel" -dtb "$dtb" -drive if=sd,format=raw,file=$sd || echo "boot $boot: timed out or failed"
	cat out >> serial
done
mtype -i "$partition" ::/report.txt > report || true
grep "CRAMPON-PI-OK $loader" report || {
	tr -d '\000\r' < serial | tail -n 60
	cat report
	echo "Raspberry Pi $model: no CRAMPON-PI-OK $loader"
	exit 1
}
