#!/bin/sh
# Build hook: put newer packages of what starts a Raspberry Pi in the image,
# because the test's machine has no network.
set -eu
dir=/usr/share/upgrade
mkdir -p $dir
apk fetch -q --repository https://dl-cdn.alpinelinux.org/alpine/v3.25/main -o $dir \
	linux-rpi raspberrypi-firmware-nonfree-brcmfmac-conf raspberrypi-bootloader raspberrypi-bootloader-common \
	u-boot u-boot-raspberrypi
tar -xzOf $dir/linux-rpi-*.apk usr/share/kernel/rpi/kernel.release > $dir/release 2>/dev/null
tar -xzOf $dir/u-boot-raspberrypi-*.apk usr/share/u-boot/rpi_arm64/u-boot.bin 2>/dev/null | sha256sum | cut -d ' ' -f 1 > $dir/u-boot
tar -xzOf $dir/raspberrypi-bootloader-1*.apk boot/start4.elf 2>/dev/null | sha256sum | cut -d ' ' -f 1 > $dir/firmware
[ "$(cat $dir/release)" != "$(cat /usr/share/kernel/rpi/kernel.release)" ]
! sha256sum /boot/u-boot.bin | grep -q "$(cat $dir/u-boot)"
! sha256sum /boot/start4.elf | grep -q "$(cat $dir/firmware)"
