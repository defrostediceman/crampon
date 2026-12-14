#!/bin/sh
# Build hook: a UKI needs no boot loader, initramfs generator settings or
# file system tools, and a hard link must survive into its initramfs.
set -eu
! apk info -e grub >/dev/null
! apk info -e e2fsprogs >/dev/null
echo linked > /etc/crampon-link-a
ln /etc/crampon-link-a /etc/crampon-link-b
