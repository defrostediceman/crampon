# Boot testing

`crampon test` boots a copy of an image in QEMU and waits for the login prompt
(or root's shell, with `boot.console_autologin`) on the serial console:

```sh
crampon test image.toml          # the output of a configuration
crampon test dist/web            # an output directory
```

QEMU and UEFI firmware are installed from Alpine, so the host needs neither. It
runs rootless or as root, and in the container image.

- The copy must match `manifest.json`, and qcow2 and raw copies get 1 GiB more
  for `system.grow_root`.
- KVM is used for the host's architecture when available; others are emulated.
- An image without a serial console is refused, such as one for a
  [physical machine](physical.md). Build it with
  `--set boot.serial_console=true` to test it.
- It cannot boot [Raspberry Pi](raspberry-pi.md) images.
- A [live ISO](live-iso.md) boots from a CD drive, in the mode its menu starts by
  default.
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
| `--expect regex` | none | Must also appear in the output, such as a line a first-boot script writes to `/dev/console` (Go regular expression). |
| `--timeout seconds` | `300` | How long to wait. |
| `--cidata dir` | none | Attach the directory's NoCloud files as a read-only `cidata` disk. |
| `--set table.key=value` | none | The overrides the image was built with. |
| `--no-cache` | off | Do not use the [package cache](installation.md#package-cache). |
