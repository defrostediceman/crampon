# Boot testing

`crampon test` boots a copy of an image in QEMU and waits for the login prompt
(or root's shell, with `boot.console_autologin`) on the serial console:

```sh
crampon test image.toml          # the output of a configuration
crampon test dist/alpine-minimal # an output directory
```

QEMU and UEFI firmware are installed from Alpine, so the host needs neither. It
runs rootless or as root, and in the container image.

- The copy must match `manifest.json`, and qcow2 and raw copies get 1 GiB more
  for `system.grow_root`.
- KVM is used for the host's architecture when available; others are emulated.
- A UKI boots as the VM's kernel, with no disk and enough memory for its root
  file system.
- An image signed for [Secure Boot](configuration.md#secure-boot) boots with it
  enforced and only the image's certificate trusted. On aarch64 it boots with
  Secure Boot off, as QEMU has no firmware for it.
- An OCI image runs in Podman or Docker without a network.
- With `--expect`, an OCI image's own command must print a match; otherwise a
  shell prints the Alpine release.
- With `--expect`, a VM may restart before the match appears. Without it, a
  restart fails the test.
- On failure it prints the last 120 lines of the console and exits 1.

| Option | Default | Meaning |
| --- | --- | --- |
| `--expect regex` | none | Must also appear in the output, such as a first-boot script's (Go regular expression). |
| `--timeout seconds` | `300` | How long to wait. |
| `--cidata dir` | none | Attach the directory's NoCloud files as a read-only `cidata` disk. |
| `--set table.key=value` | none | The overrides the image was built with. |
| `--no-cache` | off | Do not use the [package cache](installation.md#package-cache). |

## USB drives

From a checkout, `just install-test` boots an image for
[physical machines](physical.md) as a USB drive, installs it to a blank NVMe
disk with `setup-disk`, and boots that disk alone. An Alpine 3.24 system then
upgrades itself to 3.25 and restarts. A second argument holds `setup-disk`
options that encrypt the disk:

```sh
just test-keys   # for the Secure Boot configuration
crampon build tests/integration/physical-secure-boot.toml
just install-test tests/integration/physical-secure-boot.toml "-e -L"
```

## Raspberry Pi

`crampon test` cannot boot [Raspberry Pi](raspberry-pi.md) images. From a
checkout, `just raspberry-pi-test` boots one as the SD card of an emulated
Raspberry Pi 3 B and 4 B. The image then upgrades its own kernel, U-Boot and
firmware from Alpine 3.23's to 3.25's, and restarts:

```sh
crampon build tests/integration/raspberry-pi.toml
just raspberry-pi-test tests/integration/raspberry-pi.toml
```

QEMU emulates no Raspberry Pi 5, and does not run the Raspberry Pi's own
firmware, so U-Boot is started directly.

## Interactive console

From a checkout, `just vm` boots a qcow2 image in Podman with its serial
console in the terminal:

```sh
just vm dist/alpine-minimal/disk.qcow2
just vm disk.qcow2 x86_64 4G 4   # architecture, memory and CPUs
```

It has network access and changes the image itself. `Ctrl-C` stops the VM.
