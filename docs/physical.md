# USB drives and physical machines

With `system.physical = true`, a disk image boots real hardware. Write it to a
USB drive, start a machine from it, and if you like what you see, install it to
the machine's own disk.

```toml
schema_version = 1

[image]
name = "usb"

[alpine]
branch = "v3.25"
repositories = ["main", "community"]

[boot]
console_autologin = true

[system]
physical = true
grow_root = true
```

[`examples/usb.toml`](../examples/usb.toml) is this configuration, and
`crampon new` writes one like it, with answer 2.

## What it changes

| Setting | Default with `physical` |
| --- | --- |
| `image.format` | `raw`. |
| `kernel.flavour` | `lts`, which has the drivers `virt` leaves out. |
| `kernel.initramfs_features` | `ata`, `mmc`, `nvme`, `scsi`, `usb` and `virtio`. |
| `image.size` | `4GiB`. |
| `boot.serial_console`, `system.import_credentials` | `false`. |

- Kernel and service messages go to the screen.
- `linux-firmware` is added: all of it, nearly 1 GB. To save space, list only
  what the machine needs in `alpine.packages`, such as `linux-firmware-intel`.
- Machines need UEFI, with **Secure Boot off** unless the image is
  [signed](#with-a-uki). BIOS is not supported. A [Raspberry Pi](raspberry-pi.md)
  needs neither.
- The keyboard layout is US. For another, run `setup-keymap gb gb` on the started
  machine, before you set a disk passphrase. It needs a network.

### Logging in

Images have no passwords, so nobody can log in at the screen by default. Either:

- set `boot.console_autologin`, which gives a root shell to anyone at the
  machine; or
- set a password in a [build hook](hooks.md): `echo 'root:HASH' | chpasswd -e`,
  with the hash from `openssl passwd -6`. Anyone with the image can try to guess
  it, so make it a strong one.

## Write the drive

```sh
crampon new   # answer 2, or write image.toml yourself and run crampon build
sudo crampon flash
```

`flash` lists the USB drives and SD cards, and **erases the one whose name you
type**.

- It never offers built-in disks, or a drive that took another's name while it
  asked. It refuses a drive that is in use: unmount its partitions first.
- It refuses an image older than its configuration: build it again. A changed key,
  passphrase or other file that the configuration refers to goes unnoticed.
- It reads the drive back to check it, which also finds drives that are smaller
  than they say.
- `--yes --drive sdb` writes to `sdb` without asking.
- Any other tool that writes `disk.raw` to a drive works too, such as `dd`.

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
[DHCP](configuration.md#networking). For another port, run `setup-interfaces` on
the machine. For Wi-Fi, see [its settings](configuration.md#wi-fi).

The new system gets:

- the same packages, plus firmware for the machine's hardware;
- `/etc`, `/home`, `/root`, `/opt`, `/srv`, `/usr/local` and `/var` (without
  caches and logs), with the changes you made;
- the home directories and files the configuration puts elsewhere;
- its own SSH host keys and machine ID.

Container images, containers and their volumes, in `/var/lib/containers`, are not
copied. The new system downloads the images of its
[kube files](configuration.md#containers-with-podman) and starts them afresh, so
it needs a network at its first boot.

Files that a build hook put elsewhere are not copied, unless you add their
paths with `lbu include`.

First-boot scripts that have finished do not run again. One that runs `setup-disk`
itself does, so make it stop when the disk is not blank.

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
