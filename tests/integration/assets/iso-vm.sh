#!/bin/sh
# In the QEMU container of `just iso-test`: start /work/usb.raw, a USB drive that
# holds the live ISO and free space, twice with its changes kept, then in memory,
# which must not write to the drive. iso-first-boot.sh in the guest does the rest.
set -eu
accel=tcg cpu=max
[ ! -r /dev/kvm ] || { accel=kvm cpu=host; }
mkfifo /tmp/serial.in /tmp/serial.out

boot() { # NAME WANTED KEYS QEMU-ARGUMENTS...
	name=$1 want=$2 keys=$3; shift 3
	log=/work/$name.log
	: > "$log"
	cp /usr/share/qemu/edk2-i386-vars.fd /tmp/vars.fd
	cat /tmp/serial.out > "$log" &
	qemu-system-x86_64 -machine "q35,accel=$accel" -cpu "$cpu" -smp 2 -m 1G -nodefaults -display none -vga std \
		-drive if=pflash,format=raw,unit=0,readonly=on,file=/usr/share/qemu/edk2-x86_64-code.fd \
		-drive if=pflash,format=raw,unit=1,file=/tmp/vars.fd \
		-chardev pipe,id=serial,path=/tmp/serial -device isa-serial,chardev=serial -monitor none \
		-device qemu-xhci -device virtio-rng-pci \
		-drive if=none,id=usb,format=raw,file=/work/usb.raw -device usb-storage,drive=usb "$@" &
	qemu=$!
	exec 3> /tmp/serial.in
	n=0 chosen=
	while kill -0 $qemu 2> /dev/null; do
		sleep 1; n=$((n + 1))
		[ $n -lt 400 ] || { echo "$name: timed out"; kill $qemu || true; }
		if [ -z "$chosen" ] && grep -q "changes are kept" "$log"; then
			printf "$keys" >&3
			chosen=yes
		fi
		! grep -q "CRAMPON-ISO-OK memory" "$log" || kill $qemu 2> /dev/null || true
	done
	exec 3>&-
	grep "$want" "$log" || { tail -n 80 "$log"; echo "$name: no $want"; exit 1; }
}
boot first CRAMPON-ISO-UPGRADED '\033[B\r'
# another drive with such a partition must not take its place
truncate -s 64M /work/other.raw
mkfs.ext4 -q -L crampon-data /work/other.raw
boot second "CRAMPON-ISO-OK persistent" '\033[B\r' -drive if=virtio,format=raw,file=/work/other.raw
before=$(sha256sum /work/usb.raw)
boot memory "CRAMPON-ISO-OK memory" '\r'
[ "$before" = "$(sha256sum /work/usb.raw)" ] || { echo "the drive changed while the system ran in memory"; exit 1; }
