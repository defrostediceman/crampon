# Troubleshooting

## A rootless build is not possible

The build stops before downloading anything and says why: `newuidmap` or
`newgidmap` missing, no range of 65536 IDs in `/etc/subuid` or `/etc/subgid`,
or user namespaces disabled or restricted (Ubuntu 23.10 and later, through
AppArmor). Fix that, or build as root with `sudo crampon build image.toml`.

## Building for another architecture is refused

The host has no QEMU user-mode emulator registered for the image's
architecture with the `F` flag; see
[other architectures](installation.md#other-architectures).

## "Installing image tools" fails

The tools come from the configured mirror's `main` and `community`
repositories: check that the mirror is reachable and serves both.

## A package or kernel version is not found

Validation does not check that packages exist. Check that the package, or the
exact version, is in the branch, architecture and repositories configured.
Crampon never falls back to another branch or version.

## The output directory already exists

Crampon never overwrites output. Choose another `image.output_dir`, or move
the existing one away first.

## A build was interrupted

Nothing is mounted on the host, so an interrupted build leaves no mounts or
devices. Ctrl-C, SIGTERM or closing the terminal stops it within moments and
removes its work directory (`.crampon-work-*` beside the output). A second
Ctrl-C, or SIGKILL, ends Crampon at once: the build still stops, but a few
megabytes of the work directory remain; remove them with `rm -r`.

## `crampon test` fails

It prints the last 120 lines of the console. The image needs
`boot.serial_console = true`; see [boot testing](testing.md).
