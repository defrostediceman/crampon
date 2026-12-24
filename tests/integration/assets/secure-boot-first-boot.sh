#!/bin/sh
sh /usr/share/upgrade/secure-boot.sh || { echo "CRAMPON-SECURE-BOOT-FAILED" > /dev/console; exit 0; }
[ ! -e /etc/uefi-keys/db.key ] || { echo "CRAMPON-SECURE-BOOT-FAILED: key in the image" > /dev/console; exit 0; }
echo "CRAMPON-SECURE-BOOT-OK" > /dev/console
