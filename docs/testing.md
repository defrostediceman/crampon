# Boot testing

`crampon test` boots an image and waits until its serial console shows the
login prompt (or root's shell prompt, with `boot.console_autologin`):

```sh
crampon test image.toml          # the configuration's output
crampon test dist/alpine-minimal # an output directory
```

It installs QEMU and its UEFI firmware from Alpine into a private root for
the host's architecture, verified like every other package, and boots a copy
of the image with fresh firmware variables, so the host needs neither and the
published image is never changed. The image is the one `manifest.json` names,
and the copy must match the manifest's checksum. The test runs in the same private
namespaces as a build, rootless or as root, and in the container image.

The image needs `boot.serial_console = true`: the test watches the serial
console. An OCI container image is not booted; run it with a container
runtime. An image for the host's architecture boots with KVM when `/dev/kvm`
is usable; anything else, such as an aarch64 image on x86_64, is emulated,
which is slower but needs nothing extra.

| Option | Default | Meaning |
| --- | --- | --- |
| `--expect regex` | none | Regular expression (Go RE2 syntax) that must also appear on the console, such as a first-boot script's output. |
| `--timeout seconds` | `300` | How long to wait. |
| `--set table.key=value` | none | With a configuration, the same overrides it was built with, so the test finds that build's output. |
| `--no-cache` | off | Neither use nor fill the package cache for QEMU's packages (see [installation](installation.md)). |
| `--cidata dir` | none | Attach a NoCloud seed: the `meta-data`, `user-data`, `network-config` and `vendor-data` files in the directory (regular files only; nothing else is copied) as a read-only FAT disk labelled `cidata`. |

The disk copy is enlarged by 1 GiB first, as a VM's disk often is, so an
image with `system.grow_root` has room to grow (a format `qemu-img` cannot
resize, such as vhdx, boots at its size). On failure the last 120 console
lines are printed and the exit status is 1.
