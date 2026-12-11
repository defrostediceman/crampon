# Troubleshooting

## A rootless build is not possible

The build says why. Rootless mode needs unprivileged user namespaces plus
either `newuidmap`, `newgidmap` and 65536 subordinate IDs, or a usable
`/dev/fuse` for the automatic `fuse-overlayfs` fallback. Fix the reported
requirement, or use `sudo`.

## Building for another architecture is refused

No QEMU user-mode emulator is registered with the `F` flag; see
[other architectures](installation.md#other-architectures).

## A package or kernel version is not found

Validation does not check packages. Check the branch, architecture and
repositories; Crampon never falls back to another version. "Installing image
tools" needs the mirror's `main` and `community`.

## A build was interrupted

Nothing is mounted on the host. Ctrl-C removes the work directory
(`.crampon-work-*` beside the output); after a second Ctrl-C or SIGKILL,
remove it by hand.

## The VM stops after "Booting Alpine Linux"

The console it shows is not enabled. Both are on by default with the `virt`
kernel.

vmspawn, spawnah and libvirt's virtio console use `hvc0`
(`boot.virtio_console`, `virt` kernel only). Most others use the serial port
(`boot.serial_console`).

## `crampon test` fails

It prints the last 120 lines of the console, which needs
`boot.serial_console`; see [boot testing](testing.md).
