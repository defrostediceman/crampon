# Boot testing

`crampon test` boots an image and waits for its login prompt (or root's shell,
with `boot.console_autologin`) on the serial console:

```sh
crampon test image.toml          # the output of a configuration
crampon test dist/alpine-minimal # an output directory
```

It installs QEMU and UEFI firmware from Alpine for the host, checked like any
package, and boots a copy of the image with fresh firmware variables, so the
host needs neither and the image itself is never changed. It runs in private
namespaces like a build, rootless or as root, and in the container image.

- The image needs `boot.serial_console = true`.
- An OCI image is loaded into Podman (or Docker) and run without a network:
  its own command with `--expect`, otherwise a shell printing the Alpine
  release. A container has no login prompt, so `--expect` matches the
  command's output.
- The copy must match the checksum in `manifest.json`.
- It is enlarged by 1 GiB first, so `system.grow_root` has room to grow
  (only qcow2 and raw can be resized; other formats boot at their size).
- An image for the host's architecture boots with KVM when `/dev/kvm` is
  usable; others, such as aarch64 on x86_64, are emulated.
- On failure it prints the last 120 lines of the console and exits 1.

| Option | Default | Meaning |
| --- | --- | --- |
| `--expect regex` | none | Must also appear on the console, such as a first-boot script's output (Go regular expression). |
| `--timeout seconds` | `300` | How long to wait. |
| `--cidata dir` | none | Attach a NoCloud seed: `meta-data`, `user-data`, `network-config` and `vendor-data` from the directory, as a read-only FAT disk labelled `cidata`. |
| `--set table.key=value` | none | The overrides the image was built with, so a configuration finds its output. |
| `--no-cache` | off | Do not use the [package cache](installation.md#package-cache). |
