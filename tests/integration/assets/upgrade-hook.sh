#!/bin/sh
# Build hook: put a newer kernel's package in the image, because a boot test
# has no network.
set -eu
mkdir -p /usr/share/upgrade
apk fetch -q --repository https://dl-cdn.alpinelinux.org/alpine/v3.25/main -o /usr/share/upgrade linux-virt
tar -xzOf /usr/share/upgrade/linux-virt-*.apk usr/share/kernel/virt/kernel.release > /usr/share/upgrade/release 2>/dev/null
[ "$(cat /usr/share/upgrade/release)" != "$(cat /usr/share/kernel/virt/kernel.release)" ]
