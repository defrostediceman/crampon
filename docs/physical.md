# USB drives and physical machines

With `system.physical = true`, a disk image boots real hardware. Write it to a
USB drive, start a machine from it, and if you like what you see, install it to
the machine's own disk.

```toml
schema_version = 1

[image]
name = "usb"
format = "raw"

[alpine]
branch = "v3.25"
repositories = ["main", "community"]

[boot]
console_autologin = true

[system]
physical = true
grow_root = true
```

[`examples/usb.toml`](../examples/usb.toml) is this configuration.

## What it changes

| Setting | Default with `physical` |
| --- | --- |
| `kernel.flavour` | `lts`, which has the drivers `virt` leaves out. |
| `kernel.initramfs_features` | `ata`, `mmc`, `nvme`, `scsi`, `usb` and `virtio`. |
| `image.size` | `4GiB`. |
| `boot.serial_console`, `system.import_credentials` | `false`. |

- Kernel and service messages go to the screen.
- `linux-firmware` is added: all of it, nearly 1 GB. To save space, list only
  what the machine needs in `alpine.packages`, such as `linux-firmware-intel`.
- Machines need UEFI, except a [Raspberry Pi](raspberry-pi.md). BIOS is not
  supported.

### Logging in

Images have no passwords, so nobody can log in at the screen by default. Either:

- set `boot.console_autologin`, which gives a root shell to anyone at the
  machine; or
- set a password in a [build hook](hooks.md), with `chpasswd`.

## Write the drive

Find the drive's name with `lsblk`. **This erases it.**

```sh
crampon build usb.toml
sudo dd if=dist/usb/disk.raw of=/dev/sdX bs=4M conv=fsync status=progress
```

The drive is a normal, writable system: what you change stays on it.
`system.grow_root` lets it fill the drive.

## Install to the machine's disk

Alpine's own `setup-disk` installs the running system. As root, **with the disk
to erase**:

```sh
setup-disk -m sys /dev/nvme0n1
```

Run without arguments, it lists the disks and asks. It needs a network
connection, since it downloads the packages again. If that fails with an error
from `apk`, such as `I/O error`, run it again.

By default the first wired port, `eth0`, uses
[DHCP](configuration.md#networking). For another port, or for Wi-Fi with
`wpa_supplicant` in `alpine.packages`, run `setup-interfaces` on the machine.

The new system gets:

- the same packages, plus firmware for the machine's hardware;
- `/etc`, `/home`, `/root`, `/opt`, `/srv`, `/usr/local` and `/var` (without
  caches and logs), with the changes you made;
- the home directories and files the configuration puts elsewhere;
- its own SSH host keys and machine ID.

Files that a build hook put elsewhere are not copied, unless you add their
paths with `lbu include`.

First-boot scripts do not run again.

Afterwards, shut down and **unplug the drive**, or the machine may start from
it again. If you keep using the drive with that machine, first remove the swap
line that `setup-disk` added to the drive's own `/etc/fstab`: it names the
machine's disk.

### End console autologin

`boot.console_autologin` is copied too. On the installed system, set a password
for root, and make each console ask for it from the next boot:

```sh
passwd
sed -i 's|^::respawn:/usr/libexec/crampon/getty \(.*\)|\1::respawn:/sbin/getty -L 0 \1 vt100|' /etc/inittab
```

### Encrypt the disk

`-e -L` encrypts the root file system and swap with LUKS. It asks for a
passphrase, and so does every boot:

```sh
setup-disk -e -L -m sys /dev/nvme0n1
```

- Keep `-L`, or add `-s 0` for no swap: with `-e` alone, swap is a separate
  partition that is **not encrypted**.
- Each installation has its own encryption key.
- The EFI system partition, which holds the kernel and initramfs, is not
  encrypted. Someone with the machine in their hands could replace them to
  learn the passphrase. A [signed UKI](#with-a-uki), on firmware that enforces
  Secure Boot, makes that much harder.

### With a UKI

An image with [`boot.loader = "uki"`](configuration.md#boot-loader) has no boot
loader for `setup-disk` to install, so say so:

```sh
BOOTLOADER=none setup-disk -m sys /dev/nvme0n1
```

The new disk gets its own UKI, signed if the image has a key, with or without
encryption.

For [Secure Boot](configuration.md#secure-boot), add the certificate to the
signature database (`db`) in the machine's firmware settings. Most take it in
DER form, from a FAT-formatted drive:

```sh
openssl x509 -in keys/db.crt -outform DER -out db.cer
```

Keep the keys already there: the machine's own devices may need them. An
installed system holds the signing key too, as the drive does.
