# Raspberry Pi

With `kernel.flavour = "rpi"`, a disk image starts a 64-bit Raspberry Pi from an
SD card:

```toml
schema_version = 1

[image]
name = "raspberry-pi"
arch = "aarch64"
format = "raw"

[alpine]
branch = "v3.25"
repositories = ["main", "community"]

[kernel]
flavour = "rpi"

[boot]
console_autologin = true

[system]
physical = true
grow_root = true

[services]
default = ["ntpd"]
```

[`examples/raspberry-pi.toml`](../examples/raspberry-pi.toml) is this
configuration. On an x86_64 machine, building it needs
[emulation](installation.md#other-architectures).

## Models

The image holds what Alpine's 64-bit U-Boot supports: the Raspberry Pi 3, 4 and
5, and the boards based on them, such as the Zero 2 W, 400 and Compute Modules.

| Model | Tested |
| --- | --- |
| 3 B, 4 B | In QEMU, without the Raspberry Pi's own firmware: Alpine 3.23, upgraded to 3.25's kernel, U-Boot and firmware. |
| Compute Module 5 Lite | On the board, from an SD card, with GRUB: Alpine 3.25, with its kernel, U-Boot and firmware installed again. |
| 5 and others | No. |

- A unified kernel image has been tested in QEMU only.
- Start a Raspberry Pi 5 or Compute Module 5 from an SD card. U-Boot found no
  USB on the Compute Module 5, and NVMe has not been tried.

## Write the card

Find the card's name with `lsblk`. **This erases it.**

```sh
crampon build raspberry-pi.toml
sudo dd if=dist/raspberry-pi/disk.raw of=/dev/sdX bs=4M conv=fsync status=progress
```

The card is a normal, writable system, and `system.grow_root` lets it fill the
card. There is nothing to install: `setup-disk` is for
[other machines](physical.md).

The Zero 2 W and 3 A+ have no wired network. For Wi-Fi, add `wpa_supplicant` to
`alpine.packages` and run `setup-interfaces`.

Log in at the screen or over [SSH](configuration.md#users-and-ssh); see
[logging in](physical.md#logging-in).

## How it starts

The Raspberry Pi's firmware starts U-Boot, which starts GRUB, as on other
machines, or a unified kernel image with
[`boot.loader = "uki"`](configuration.md#boot-loader).

- The disk has an MBR partition table, which every model can read.
- The firmware's settings, such as overlays, go in `/boot/usercfg.txt`. Write it
  in a [build hook](hooks.md) or on the Raspberry Pi. A few, such as `gpu_mem`,
  work only in `/boot/config.txt`: keep its `kernel` line.
- `/boot/cmdline.txt` has no effect: the kernel's command line comes from GRUB or
  the UKI.
- [Secure Boot](configuration.md#secure-boot) is refused: nothing would check
  that U-Boot itself is the one you installed.
- `boot.serial_console` is refused, as the port's name differs between models.
- Of [physical machines' defaults](physical.md#what-it-changes), two differ:
  `image.size` is `2GiB`, and only the Raspberry Pi's own firmware is added.
- `crampon test` cannot boot the image. In the
  [GitHub Action](github-action.md), set `boot-test: "false"`.

## Upgrades

`apk upgrade` updates the kernel, U-Boot and the Raspberry Pi's firmware on the
card. GRUB stays as it was built, and so does the firmware in the EEPROM of a
Raspberry Pi 4 or 5.

Alpine leaves U-Boot out of `/boot`, so the image has an `apk` hook that copies
it there, `/etc/apk/commit_hooks.d/crampon-u-boot`. `apk` succeeds even if the
hook fails: check its output for `crampon-u-boot: ERROR` before you restart.

## The clock

Most models have no hardware clock. The image starts with the time it was last
shut down at, so enable `ntpd`, as above, to set it from the network.

A Raspberry Pi 5 has a clock, which needs a battery. To use it, add `hwclock` to
`services.boot`.
