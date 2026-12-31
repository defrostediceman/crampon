# Raspberry Pi

With this setting, a disk image starts a 64-bit Raspberry Pi from an SD card:

```toml
[kernel]
flavour = "rpi"
```

`crampon new` writes a whole configuration, with answer 3, like
[`examples/raspberry-pi.toml`](../examples/raspberry-pi.toml). On an x86_64
machine, building it needs [emulation](installation.md#other-architectures).

## Models

The image holds what Alpine's 64-bit U-Boot supports: the Raspberry Pi 3, 4 and
5, and the boards based on them, such as the Zero 2 W, 400 and Compute Modules.

| Model | Tested |
| --- | --- |
| 3 B, 4 B | In QEMU, without the Raspberry Pi's own firmware: Alpine 3.23, upgraded to 3.25's kernel, U-Boot and firmware. |
| Compute Module 5 Lite | On the board, from an SD card, with GRUB: Alpine 3.25, with its kernel, U-Boot and firmware installed again. |
| 5 (1 GB) | On the board, from an SD card, with GRUB: Alpine 3.25, eight cold starts, wired network, and its kernel, U-Boot and firmware installed again. |
| Others | No. |

- A unified kernel image has been tested in QEMU only.
- Start a Raspberry Pi 5 or Compute Module 5 from an SD card. U-Boot found no
  USB on the Compute Module 5, and NVMe has not been tried.

## Write the card

```sh
crampon new   # answer 3, or write image.toml yourself and run crampon build
sudo crampon flash
```

[`flash`](physical.md#write-the-drive) lists the SD cards and USB drives, and
**erases the one whose name you type**.

### With Raspberry Pi Imager

`crampon imager` writes a list that shows the image in
[Raspberry Pi Imager](https://www.raspberrypi.com/software/) 2, on Linux, macOS
or Windows. To let others download the image, compress it and say where you will
publish it:

```sh
xz -k -T0 dist/alpine/disk.raw   # dist/<name>
crampon imager --url https://example.org/pi/disk.raw.xz > pi.rpi-imager-manifest
```

- Open the list by double-clicking it, or in Imager under **App Options**,
  **Content Repository**. It can be published too, as `pi.json`.
- Without `--url`, the list points at the image on this computer.
- Imager offers no customisation: set the user, SSH keys and Wi-Fi in the
  configuration.

## The running card

The card is a normal, writable system, and `system.grow_root` lets it fill the
card. There is nothing to install: `setup-disk` is for
[other machines](physical.md).

The Zero 2 W and 3 A+ have no wired network: give them
[Wi-Fi](configuration.md#wi-fi). It has not been tested on a Raspberry Pi.

Log in at the screen or over [SSH](configuration.md#users-and-ssh); see
[logging in](physical.md#logging-in).

## How it starts

The Raspberry Pi's firmware starts U-Boot, which starts GRUB, as on other
machines, or a unified kernel image with
[`boot.loader = "uki"`](configuration.md#boot-loader).

- The disk has an MBR partition table, which every model can read.
- The firmware's settings, such as overlays, go in `/boot/usercfg.txt`. Write it
  in a [build hook](hooks.md) or on the Raspberry Pi. A few, such as `gpu_mem`,
  work only in `/boot/config.txt`: keep its `kernel` line, or the build fails.
- `/boot/cmdline.txt` has no effect with U-Boot: the kernel's command line comes
  from GRUB or the UKI. It counts only if you change `/boot/config.txt` to start
  the kernel directly.
- [Secure Boot](configuration.md#secure-boot) is refused: nothing would check
  that U-Boot itself is the one you installed.
- `boot.serial_console` is refused, as the port's name differs between models.
- Of [physical machines' defaults](physical.md#what-it-changes), two differ:
  `image.size` is `2GiB`, and only the Raspberry Pi's own firmware is added.
- `crampon test` cannot boot the image. In the
  [GitHub Action](github-action.md), set `boot-test: "false"`.

### A Raspberry Pi 5 stops at the U-Boot logo

U-Boot waits two seconds for a key, and listens on the serial port too. Anything
that arrives there stops it, and with nothing on the debug connector, that can
reportedly be noise. `enable_uart=0` does not help.

If yours stops, have the firmware start the kernel itself, without U-Boot, in a
[build hook](hooks.md):

```sh
cat > /boot/config.txt <<'EOF'
arm_64bit=1
kernel=vmlinuz-rpi
initramfs initramfs-rpi
include usercfg.txt
EOF
root=$(awk '$2 == "/" { print $1 }' /etc/fstab)
echo "root=$root rootfstype=ext4 modules=mmc console=tty0" > /boot/cmdline.txt
```

## Upgrades

`apk upgrade` updates the kernel, U-Boot and the Raspberry Pi's firmware on the
card. GRUB stays as it was built, and so does the firmware in the EEPROM of a
Raspberry Pi 4 or 5.

Alpine leaves U-Boot out of `/boot`, so the image has an `apk` hook that copies
it there, `/etc/apk/commit_hooks.d/crampon-u-boot`. `apk` succeeds even if the
hook fails: check its output for `crampon-u-boot: ERROR` before you restart.
Once `/boot` has space again, `apk fix` retries the copy.

## The clock

Most models have no hardware clock. The image starts with the time it was last
shut down at, so enable `ntpd`, as the example does, to set it from the network.

A Raspberry Pi 5 has a clock, which needs a battery. To use it, add `hwclock` to
`services.boot`.
