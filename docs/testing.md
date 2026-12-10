# Boot testing

`crampon test` boots a copy of an image in QEMU and waits for the login prompt
(or root's shell, with `boot.console_autologin`) on the serial console:

```sh
crampon test image.toml          # the output of a configuration
crampon test dist/alpine-minimal # an output directory
```

QEMU and UEFI firmware are installed from Alpine, so the host needs neither. It
runs rootless or as root, and in the container image.

For an interactive serial console, run a qcow2 image through the Podman-backed
development launcher:

```sh
just vm dist/alpine-desktop/disk.qcow2
just vm disk.qcow2 x86_64 4G 4  # architecture, memory and CPUs are optional
```

The qcow2 is writable, user-mode networking is enabled, and `Ctrl-C` stops the
VM. The architecture defaults to the host architecture.

- The copy must match `manifest.json`, and qcow2 and raw copies get 1 GiB more
  for `system.grow_root`.
- KVM is used for the host's architecture when available; others are emulated.
- An OCI image runs in Podman or Docker without a network.
- With `--expect`, an OCI image's own command must print a match; otherwise a
  shell prints the Alpine release.
- On failure it prints the last 120 lines of the console and exits 1.

| Option | Default | Meaning |
| --- | --- | --- |
| `--expect regex` | none | Must also appear in the output, such as a first-boot script's (Go regular expression). |
| `--timeout seconds` | `300` | How long to wait. |
| `--cidata dir` | none | Attach the directory's NoCloud files as a read-only `cidata` disk. |
| `--set table.key=value` | none | The overrides the image was built with. |
| `--no-cache` | off | Do not use the [package cache](installation.md#package-cache). |
