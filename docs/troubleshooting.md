# Troubleshooting

## A rootless build is not possible

The build says why: `newuidmap` missing, no 65536 IDs in `/etc/subuid`, or user
namespaces restricted (Ubuntu 23.10 and later). Fix that, or use `sudo`.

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

The console it shows is not enabled. vmspawn, spawnah and libvirt's virtio
console use `hvc0`, which needs `boot.virtio_console` and the `virt` kernel;
most others use the serial port, `boot.serial_console`. Both are on by default
with the `virt` kernel.

## `crampon test` fails

It prints the last 120 lines of the console, which needs
`boot.serial_console`; see [boot testing](testing.md).
