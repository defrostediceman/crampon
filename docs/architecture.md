# Architecture

```text
image.toml (+ extends, --set)
    | parse strictly, apply defaults, validate offline
    v
frontend: check the host, resolve the Alpine branch, stage inputs
    v
backend (crampon re-run in private mount and PID namespaces,
         plus a user namespace when rootless)
    | install image tools from Alpine into a tools root
    | install Alpine into a directory with apk.static
    | configure it, run the guest script and build hooks in a chroot
    | initramfs and GRUB, or a UKI
    v
ESP (mkfs.fat, mcopy) + ext4 (mkfs.ext4 -d) -> GPT (or MBR) disk -> qemu-img convert
   or, for uki: the directory as an initramfs (cpio, zstd), appended with the
                kernel to systemd's EFI stub as PE sections
   or, for oci: the directory as one layer of an OCI image archive
    v
frontend: verify, write manifest.json and SHA256SUMS, publish with sbom.cdx.json
```

## Following alpine-make-vm-image

`internal/backend` does what
[`alpine-make-vm-image`](https://github.com/alpinelinux/alpine-make-vm-image)
does: the same base packages, mkinitfs features, `fstab`, network defaults,
OpenRC services and partition layout.

Those values are in `internal/backend/facts.go`, and `TestFactsMatchUpstream`
checks them against the copy in `third_party/alpine-make-vm-image/`.

That copy is never run. It is embedded because it also supplies Alpine's
signing keys and the `apk.static` pin.

## What differs

**No mounted image or host tools.** Alpine is installed into a directory, and
the disk is assembled from it with tools installed from Alpine.

**Namespaces.** Crampon re-runs itself as PID 1 of new PID and mount
namespaces, so everything the build starts or mounts ends with it. Rootless, a
user namespace maps root to you. It prefers a full subordinate-ID mapping; with
only one mapped ID, a private `fuse-overlayfs` mount records guest ownership in
extended attributes and presents it to APK, hooks, ext4 and OCI assembly.

**Private work.** A direct root build keeps its work in a root-controlled
directory on the output file system, then atomically publishes the completed
artefact. Sudo and local container callers already control their root process.

**GRUB** is laid out as `grub-install --removable` would, without probing a
device.

**The EFI system partition** is mounted by its volume ID rather than its label,
which another disk in the machine may share.

**UKIs on a disk** are made by Alpine's `secureboot-hook`, run in the chroot
exactly as the guest runs it on kernel upgrades.

**Consoles.** aarch64 uses `ttyAMA0` rather than `ttyS0`, and the virtio
console is on by default.

**Other architectures** run the image's programs through the host's QEMU
user-mode emulator.

## Trust

Configurations and their files are data, validated and copied before use.
Hook scripts are trusted code. Mirror metadata and the guest's report are
validated; the signing keys and `apk.static` are pinned. See
[security](security.md).
