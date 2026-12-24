#!/bin/sh
# In the QEMU container of `just install-test`: boot /work/usb.raw as a USB
# drive beside a blank NVMe disk, then the disk alone. install.sh in the guest
# does the rest. With /work/vars.fd, the firmware enforces Secure Boot. $1 holds
# setup-disk options that encrypt the disk, if any: this then types the
# passphrase at the machine's USB keyboard and serial port.
set -eu
options=$1 accel=tcg cpu=max
[ ! -r /dev/kvm ] || { accel=kvm cpu=host; }
vars=/usr/share/qemu/edk2-i386-vars.fd code=/usr/share/qemu/edk2-x86_64-code.fd secure=
if [ -e /work/vars.fd ]; then
	vars=/work/vars.fd code=/usr/share/qemu/edk2-x86_64-secure-code.fd
	secure='-machine smm=on -global driver=cfi.pflash01,property=secure,value=on'
fi
mkfifo /tmp/serial.in /tmp/serial.out /tmp/monitor.in /tmp/monitor.out

boot() { # NAME WANTED QEMU-ARGUMENTS...
	name=$1 want=$2; shift 2
	log=/work/$name.log
	: > "$log"
	cp "$vars" /tmp/vars.fd # a machine that knows neither disk
	cat /tmp/serial.out > "$log" & cat /tmp/monitor.out > /dev/null &
	qemu-system-x86_64 -machine "q35,accel=$accel" -cpu "$cpu" -smp 2 -m 2G -nodefaults -display none -vga std $secure \
		-drive if=pflash,format=raw,unit=0,readonly=on,file=$code \
		-drive if=pflash,format=raw,unit=1,file=/tmp/vars.fd \
		-chardev pipe,id=serial,path=/tmp/serial -device isa-serial,chardev=serial \
		-chardev pipe,id=monitor,path=/tmp/monitor -mon chardev=monitor \
		-device qemu-xhci -device usb-kbd -device virtio-rng-pci \
		-drive if=none,id=disk,format=raw,file=/work/target.raw -device nvme,drive=disk,serial=disk \
		-netdev user,id=net -device e1000e,netdev=net \
		${options:+-fw_cfg "name=opt/crampon/options,string=$options"} "$@" &
	qemu=$!
	exec 3> /tmp/serial.in 4> /tmp/monitor.in
	n=0
	while kill -0 $qemu 2> /dev/null; do
		sleep 1; n=$((n + 1))
		[ $n -lt 700 ] || { echo "$name: timed out"; kill $qemu || true; }
		# From when the kernel starts, as GRUB would take the keys, until
		# install.sh lists the mounts.
		if [ "$name" = disk ] && [ -n "$options" ] && [ $((n % 8)) = 0 ] &&
			grep -aoE "Loading initial ramdisk|Linux version| on / type" "$log" | tail -n 1 | grep -q "^L"; then
			for key in c r a m p o n ret; do echo "sendkey $key" >&4; sleep 0.1; done
			! grep -q "passphrase" "$log" || echo crampon >&3
		fi
	done
	exec 3>&- 4>&-
	grep -q "$want" "$log" || { tail -n 80 "$log"; grep -aoE "ERROR: .{0,200}" "$log" || true; echo "$name: no $want"; exit 1; }
	grep "$want" "$log"
}
boot usb CRAMPON-INSTALLED -drive if=none,id=usb,format=raw,file=/work/usb.raw -device usb-storage,drive=usb,bootindex=0
boot disk CRAMPON-INSTALL-OK
