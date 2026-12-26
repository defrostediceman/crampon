# Live ISOs

With `image.format = "iso"`, the image starts a machine from a CD, a USB drive or
a VM's CD drive, and runs from memory. Use it for a rescue disk, a kiosk or to try
something out: the machine's own disks are not touched.

```toml
schema_version = 1

[image]
name = "rescue"
format = "iso"

[alpine]
branch = "v3.25"
packages = ["cryptsetup", "e2fsprogs-extra", "lvm2", "nvme-cli"]

[boot]
console_autologin = true # a root shell for anyone at the screen

[system]
physical = true
```

[`examples/rescue.toml`](../examples/rescue.toml) has more tools,
[`examples/rescue-desktop.toml`](#a-rescue-disk-with-a-desktop) a desktop as well,
and `crampon new` writes a configuration with answer 5.

- `system.physical` adds the drivers and firmware of
  [real machines](physical.md#what-it-changes). Leave it out for VMs.
- The machine needs UEFI, with **Secure Boot off**. BIOS is not supported.

## Write it

```sh
crampon build rescue.toml
sudo crampon flash rescue.toml   # erases the USB drive you choose
```

The output is `disk.iso`, an ISO 9660 image that is also a disk image. Burn it to
a CD, attach it to a VM as a CD, or write it to a USB drive. Tools that ask, such
as Rufus, must write it as an image ("DD mode"), not copy its files.

## A rescue disk with a desktop

[`examples/rescue-desktop.toml`](../examples/rescue-desktop.toml) starts Xfce, with
GParted, Disks, Firefox, a file manager and the terminal tools of `rescue.toml`.
From a copy of this repository:

```sh
crampon build examples/rescue-desktop.toml
sudo crampon flash examples/rescue-desktop.toml
```

- The ISO is about 1.5 GB, and the machine needs 4 GiB of memory.
- **Disks:** double-click one on the desktop to open it, encrypted ones included.
  Nothing is mounted until you do. A hibernated Windows disk opens read-only.
- **Wi-Fi:** click the network icon at the top right. A cable needs no setting up.
- **Keyboard:** the layout is US. Change it under *Settings*, *Keyboard*, *Layout*.
- **You are root**, without a password, and so is anyone at the machine.
- If the desktop cannot start, there is a root shell on the screen instead.
  `startx` tries again, and `nmtui` connects to Wi-Fi.

## In memory, or persistent

The boot menu offers both, and starts the first after five seconds:

- **In memory:** the whole system is copied into memory. Changes are lost at
  shutdown, no drive is written to, and you can unplug the USB drive or eject the
  CD once it has started.
- **Persistent:** changes are kept in a partition labelled `crampon-data`. The
  first time, it is made in the free space of the USB drive, which can take
  minutes.

Set `boot.persistence = true` to start the persistent one by default.

- The USB drive's own partition comes first. If it has none, one on another drive
  is used. The screen says which.
- A CD cannot hold the partition. Attach a drive with an ext4 file system
  labelled `crampon-data` instead: `mkfs.ext4 -L crampon-data /dev/sdb1`.
- Without a partition, or with a damaged one, the screen says so for ten seconds,
  and the system runs in memory.
- Changes belong to one build. Another build with the same partition starts
  afresh, in its own directory there. `crampon flash` erases the drive, changes
  included, so copy what you need first.
- The partition is **not encrypted**.

## What to expect

- **Memory:** the machine needs room for the compressed system, plus about 128 MiB
  and what you run. All of Alpine's firmware takes about 1 GiB: list only what you
  need in `alpine.packages`, such as `linux-firmware-intel`, or
  `linux-firmware-none` for none.
- **First boot:** in memory every boot is the first, so first-boot scripts run
  and SSH host keys are made each time.
- **Upgrades:** `apk upgrade` works, but the ISO's own kernel keeps running. Build
  a new ISO for a new kernel.
- `system.grow_root`, `[podman]` and `boot.secure_boot` are not supported.

[`setup-disk`](physical.md#install-to-the-machines-disk) installs the running system
to the machine's disk, as from a USB drive.
