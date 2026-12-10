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
does: the same base packages, mkinitfs features, `fstab`, network defaults,
OpenRC services and partition layout.

Those values are in `internal/backend/facts.go`. `TestFactsMatchUpstream`
checks them against the vendored script in `third_party/alpine-make-vm-image/`,
which is never run but is still an active embedded dependency: it supplies the
signing keys and `apk.static` pin, records their provenance, and acts as the
backend's compatibility reference.

## What differs

**No mounted image or host tools.** Alpine is installed into a directory, and
the disk is assembled from it with tools installed from Alpine.

**Namespaces.** Crampon re-runs itself as PID 1 of new PID and mount
namespaces, so everything the build starts or mounts ends with it. Rootless, a
user namespace maps root to you.

**GRUB** is laid out as `grub-install --removable` would, without probing a
device.

**Consoles.** aarch64 uses `ttyAMA0` rather than `ttyS0`, and the virtio
console is on by default.

**Other architectures** run the image's programs through the host's QEMU
user-mode emulator.

## Trust

Configurations and their files are data, validated and copied before use.
Hook scripts are trusted code. Mirror metadata and the guest's report are
validated; the signing keys and `apk.static` are pinned. See
[security](security.md).
