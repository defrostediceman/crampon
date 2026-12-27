#!/bin/sh
fail() { echo "CRAMPON-SECURE-BOOT-FAILED: $*" > /dev/console; poweroff; exit 0; }
sh /usr/share/upgrade/secure-boot.sh || fail "Secure Boot is not enforced"
[ ! -e /etc/uefi-keys/db.key ] || fail "key in the image"
echo "CRAMPON-SECURE-BOOT-OK" > /dev/console
