# Boot testing

`crampon test` boots an image and waits until its serial console shows the
login prompt:

```sh
crampon test image.toml          # the configuration's output
crampon test dist/alpine-minimal # an output directory
crampon test dist/alpine-minimal/disk.qcow2
```

It installs QEMU and its UEFI firmware from Alpine into a private root for
the host's architecture, verified like every other package, and boots a copy
of the image with fresh firmware variables, so the host needs neither and the
published image is never changed. The test runs in the same private
namespaces as a build, rootless or as root, and in the container image.

The image needs `boot.serial_console = true`: the test watches the serial
console. An image for the host's architecture boots with KVM when `/dev/kvm`
is usable; anything else, such as an aarch64 image on x86_64, is emulated,
which is slower but needs nothing extra.

| Option | Default | Meaning |
| --- | --- | --- |
| `--expect regex` | none | Extended regular expression that must also appear on the console, such as a first-boot script's output. |
| `--timeout seconds` | `300` | How long to wait. |
| `--grow size` | `1G` | Enlarge the disk copy first, as a VM's disk often is, so `system.grow_root` has room to grow; empty to keep the size. A format `qemu-img` cannot resize, such as vhdx, boots at its size. |
| `--cidata dir` | none | Attach a directory holding `user-data` and `meta-data` as a NoCloud seed (a read-only FAT disk labelled `cidata`). |
| `--console file` | none | Also save the serial console to a file. |

On failure the last 120 console lines are printed and the exit status is 1.
