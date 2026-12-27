#!/bin/sh
fail() { echo "CRAMPON-UKI-FAILED: $*" > /dev/console; poweroff; exit 0; }
# The root file system is the initramfs the kernel unpacked, not a disk.
[ "$(awk '$2 == "/" { print $3 }' /proc/mounts)" = rootfs ] || fail "root is not the initramfs"
grep -q 'root=UUID' /proc/cmdline && fail "kernel command line names a root"
# The kernel is in the image itself, and the build's EFI stub is gone.
[ -z "$(ls /boot)" ] || fail "/boot is not empty"
[ ! -e /usr/lib/systemd/boot ] || fail "the EFI stub was left installed"
# Owners, modes and hard links are those of the build.
[ "$(stat -c %U:%G:%a /home/operator/.config/app/settings)" = operator:operator:600 ] || fail "file owner or mode"
[ "$(stat -c %U:%a /home/operator/.ssh/authorized_keys)" = operator:600 ] || fail "authorized_keys owner or mode"
[ "$(stat -c %u:%a /bin/busybox)" = 0:755 ] || fail "busybox owner or mode"
[ "$(stat -c %a /tmp)" = 1777 ] || fail "/tmp mode"
[ "$(stat -c %h /etc/crampon-link-a)" = 2 ] && [ /etc/crampon-link-a -ef /etc/crampon-link-b ] || fail "hard link"
# The hypervisor's power button shuts the image down.
rc-service acpid status >/dev/null 2>&1 || fail acpid
rc-service crampon-credentials status >/dev/null 2>&1 || fail "credentials service"
[ "$(hostname)" = crampon-uki ] || fail hostname
echo "CRAMPON-UKI-OK $(uname -m)" > /dev/console
