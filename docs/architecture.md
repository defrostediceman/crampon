# Architecture

This document explains how Crampon turns a configuration into an image. For
settings, see the [configuration reference](configuration.md).

```text
image.toml
    | strict parsing, defaults, offline validation
    v
normalised configuration ---> effective summary
    |
    +-- check the host without changing it
    +-- resolve latest-stable once
    +-- snapshot local inputs
    +-- stage filesystem skeleton and guest script
    v
native backend (helper process in private user, mount and PID namespaces)
    | apk installs Alpine into a directory, base system configured as
    | alpine-make-vm-image does, guest script runs in a chroot of it
    v
guest script
    | users/network/SSH/services/hooks/report
    v
GRUB + initramfs ---> ESP (mtools) + ext4 (mkfs.ext4 -d) ---> GPT disk file
    v
verify ---> manifest/checksums ---> publish completed output
```

## The backend

`internal/backend` follows
[`alpine-make-vm-image`](https://github.com/alpinelinux/alpine-make-vm-image)
step by step: the same base packages, mkinitfs features, `fstab`, network
defaults, serial console set-up, base OpenRC services and partition layout.
Those values live in `internal/backend/facts.go`, and `TestFactsMatchUpstream`
checks each of them against the vendored upstream script in
`third_party/alpine-make-vm-image/`. That script is never run; it is the
reference the backend tracks and the source of the Alpine signing keys and
the apk-tools bootstrap pin.

What differs is how the image is produced:

- The image is never attached as a block device or mounted. Alpine is
  installed into a directory; the EFI system partition is created with
  `mkfs.fat` and filled with `mcopy`, the root file system is created from the
  directory with `mkfs.ext4 -d`, and both are written into a GPT disk file
  partitioned with `sfdisk`. `qemu-img` converts the result to qcow2.
- Images are built for x86_64 or aarch64. The guest's packages are installed
  for `image.arch`; GRUB's UEFI target (`x86_64-efi` or `arm64-efi`), the
  fallback loader name (`BOOTX64.EFI` or `BOOTAA64.EFI`) and the serial port
  follow it. When it differs from the host's architecture, the chroot runs
  the guest's programs through the host's binfmt_misc emulator.
- None of those tools come from the host. The build first installs them from
  Alpine into a separate tools root in the work directory (for the host's
  architecture, signature-checked like every other package) and runs them
  chrooted into it, with the work directory bound at `/work`. The host needs
  only the Crampon binary.
- The work runs in a helper process (the Crampon binary re-executed) that is
  PID 1 of a new PID namespace and has its own mount namespace. Without root,
  it also runs in a user namespace that maps root to the invoking user and
  guest IDs 1-65535 to the user's subordinate range, so the image's owners
  and permissions are exact. Every process the build starts, including
  anything a hook leaves running, dies with the namespace, and every mount
  disappears with it.
- The chroot gets `/proc`, `/sys` and a private `/dev` holding only a few
  device nodes. Files are written into the image through `os.Root`, so a
  symlink in the image cannot redirect a write to the host, and nothing is
  deleted while anything is still mounted beneath the image directory.
- GRUB is installed as `grub-install --removable` would lay it out: an EFI
  image at the fallback path `EFI/BOOT/BOOTX64.EFI`, GRUB's modules, font and
  environment block, and a `grub.cfg` booting the root file system by UUID.
  Nothing probes a device. In the running guest, Alpine's GRUB package
  regenerates `grub.cfg` with `grub-mkconfig` on kernel upgrades, using
  `/etc/default/grub`.

The published image has no SSH host private keys, DHCP lease, random seed, or
first-boot completion marker.

## Trust boundaries

- TOML and declared files are data, validated and copied before use.
- Build and first-boot scripts are explicitly trusted code.
- Crampon validates mirror metadata and guest reports before using them.
- The Alpine signing keys and APK bootstrap are pinned release inputs.
- A chroot is an installation mechanism, not a security boundary.
