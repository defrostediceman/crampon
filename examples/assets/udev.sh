#!/bin/sh
# Build hook for the desktops: manage devices with udev, not Alpine's default,
# mdev. Xorg finds keyboards and mice through udev, and the file manager disks.
set -eu
for service in mdev hwdrivers; do rc-update -q del "$service" sysinit; done
for service in udev udev-trigger udev-settle; do rc-update -q add "$service" sysinit; done
