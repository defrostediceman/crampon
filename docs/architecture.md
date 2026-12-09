# Architecture

```text
image.toml (+ extends, --set)
    | parse strictly, apply defaults, validate offline
    v
frontend: check the host, resolve the Alpine branch, copy inputs,
          stage files and the guest script
    v
backend helper (crampon re-run in private mount and PID namespaces,
                plus a user namespace when rootless)
    | install image tools from Alpine into a tools root
    | install Alpine into a directory with apk.static
    | configure it, run the guest script and build hooks in a chroot
    | initramfs and GRUB
    v
ESP (mkfs.fat, mcopy) + ext4 (mkfs.ext4 -d) -> GPT disk -> qemu-img convert
   or, for oci: the directory as one layer of an OCI image archive
    v
frontend: verify, write manifest.json and SHA256SUMS, publish
```

## Following alpine-make-vm-image

`internal/backend` does what
[`alpine-make-vm-image`](https://github.com/alpinelinux/alpine-make-vm-image)
does, step by step: the same base packages, mkinitfs features, `fstab`,
network defaults, base OpenRC services and partition layout. Those values are
in `internal/backend/facts.go`, and `TestFactsMatchUpstream` checks each one
against the vendored script in `third_party/alpine-make-vm-image/`. The script
is never run: it is the reference, and the source of the Alpine signing keys
and the `apk.static` pin.

How the image is produced differs:

- **No mounted image.** Alpine is installed into a directory and the disk is
  assembled from it: an EFI system partition with `mkfs.fat` and `mcopy`, an
  ext4 root with `mkfs.ext4 -d`, a GPT from `sfdisk`, and `qemu-img` for the
  output format. No block device is involved.
- **No host tools.** Those tools are installed from Alpine, for the host's
  architecture, into a tools root, and run chrooted there with the work
  directory bound at `/work`.
- **Namespaces.** The work runs in the Crampon binary re-executed as PID 1 of
  a new PID namespace with its own mount namespace. Rootless, a user namespace
  maps root to you and IDs 1 to 65535 to your subordinate range, so owners in
  the image are exact. Everything the build starts or mounts ends with it.
- **The chroot** gets `/proc`, `/sys` and a private `/dev` with a few device
  nodes. Writes into the image go through `os.Root`.
- **GRUB** is laid out as `grub-install --removable` would, without probing a
  device: an EFI image at the removable-media path, modules, font, environment
  block and a `grub.cfg` booting the root by UUID. In the guest, Alpine's GRUB
  package regenerates `grub.cfg` on kernel upgrades.
- **Smaller differences.** The initramfs is regenerated once the system is
  configured; configured files never change the owner or mode of a directory
  that already exists; the aarch64 serial console is `ttyAMA0`, where upstream
  uses `ttyS0` everywhere.
- **Architectures.** x86_64 and aarch64 images get the matching GRUB target
  and serial port. For the other architecture than the host's, the chroot runs
  the image's programs through the host's QEMU user-mode emulator.

## Trust

- Configurations and their files are data: validated and copied before use.
- Hook scripts are trusted code.
- Mirror metadata and the guest's own report are validated before use.
- The signing keys and `apk.static` are pinned inputs.

See also [security](security.md).
