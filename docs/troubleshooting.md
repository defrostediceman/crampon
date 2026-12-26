# Troubleshooting

## A package or kernel version is not found

`validate` does not check packages, and a build never falls back to another
version: check the branch, architecture and repositories. "Installing image tools"
needs the mirror's `main` and `community`.

## A package repository is unavailable, or not signed by its key

The lines above the message name the repository. Check its URL for this Alpine
release and architecture, and that `key_file` is its key under
[its original name](repositories-and-kernels.md#other-package-repositories).

## A build was interrupted

Nothing is mounted on the host. Ctrl-C removes the work directory
(`.crampon-work-*` beside the output); after a second Ctrl-C or SIGKILL,
remove it by hand.

## The VM shows nothing, or stops at "Booting from Hard Disk"

Its firmware is BIOS. Choose UEFI, also called OVMF or EFI, when you create the
VM.

## The VM stops after "Booting Alpine Linux"

The console it shows is not enabled. Both are on by default with the `virt`
kernel.

vmspawn, spawnah and libvirt's virtio console use `hvc0`
(`boot.virtio_console`, `virt` kernel only). Most others use the serial port
(`boot.serial_console`).

## cloud-init ignores EC2 metadata

It reads this only on a machine that identifies itself as EC2 or a known
compatible cloud. For another, such as OpenStack with its own product name, add
`/etc/cloud/cloud.cfg.d/20_ec2.cfg`:

```yaml
datasource:
  Ec2:
    strict_id: false
```

Without any metadata, such a VM then takes minutes to boot.

## `apk upgrade` stops with "I/O error"

The download of a package broke off. Run `apk upgrade` again **before you
restart**: half a kernel may not start.
