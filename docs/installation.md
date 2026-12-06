# Installation

## Release binary

Crampon supports Linux x86_64 (`amd64`) and aarch64 (`arm64`) build hosts.
Download the binary for yours and the checksum file from the
[latest GitHub release](https://github.com/defrostediceman/crampon/releases/latest):

```sh
arch=amd64   # or arm64
curl -LO https://github.com/defrostediceman/crampon/releases/latest/download/crampon-linux-$arch
curl -LO https://github.com/defrostediceman/crampon/releases/latest/download/checksums.txt
sha256sum --check --ignore-missing checksums.txt
chmod +x crampon-linux-$arch
sudo install -m 0755 crampon-linux-$arch /usr/local/bin/crampon
```

The release executable is built with CGO disabled and has no dynamic runtime
dependency.

## Container image

Builds can also run in the release's container image under Podman or Docker;
see [container.md](container.md).

## Build from source

The repository pins its Go toolchain in `go.mod` and uses `just` as the task
interface:

```sh
git clone https://github.com/defrostediceman/crampon.git
cd crampon
just check
just build-local
```

The resulting executable is `dist/crampon`.

## Image-build requirements

Building an image needs no image tools on the host. Each build installs
`qemu-img`, `sfdisk`, `mkfs.ext4`, `mkfs.fat` and `mcopy` from Alpine into a
private tools root (about 27 MiB, verified with the same embedded Alpine
signing keys as the guest's packages) and runs them from there, so every host
builds with the same tool versions. A build needs network access to the
Alpine mirror and to `gitlab.alpinelinux.org`, which serves the pinned
`apk.static` bootstrap.

No kernel module, mount on the host, or block device is involved.

Downloaded packages are kept between builds in `$XDG_CACHE_HOME/crampon/apk`
(normally `~/.cache/crampon/apk`, or `/root/.cache/crampon/apk` under `sudo`),
one directory per architecture, so rebuilds fetch only the package indexes.
apk still checks every cached package against the signed index. Use
`crampon build --no-cache` to neither use nor fill the cache, and delete the
directory to empty it.

A build runs either as root or rootless. Rootless builds need:

- `newuidmap` and `newgidmap` (`uidmap` on Debian and Ubuntu, `shadow-utils`
  elsewhere);
- a range of at least 65536 subordinate user and group IDs for the user in
  `/etc/subuid` and `/etc/subgid` (most distributions add one when the user
  is created);
- unprivileged user namespaces. Ubuntu 23.10 and later restrict them through
  AppArmor (`kernel.apparmor_restrict_unprivileged_userns=1`); build with
  `sudo` there, or allow them.

Crampon checks all of this before downloading build inputs, and never
installs host packages or invokes `sudo` itself.

QEMU system emulation and UEFI firmware are required only for the integration
boot test, not for ordinary image creation.

## Other architectures

A host builds images for its own architecture natively. Building for the
other one (`image.arch = "aarch64"` on an x86_64 host, or the reverse) runs
the guest's programs, such as package scripts, `mkinitfs` and hooks, through
QEMU user-mode emulation. That needs a binfmt_misc handler for the image's
architecture registered with the `F` (fix binary) flag, so it works inside
the build's chroot, and a statically linked emulator, which the chroot can
run without the host's libraries. Distribution packages register one:

```sh
sudo apt-get install qemu-user-static   # Debian and Ubuntu that still have it
sudo apt-get install qemu-user-binfmt   # newer Debian and Ubuntu, where qemu-user is static
sudo dnf install qemu-user-static       # Fedora
```

Crampon checks for the handler before building. Emulated builds are slower
(an aarch64 build on x86_64 takes about three times as long) but produce the
same image.

On Debian or Ubuntu, rootless builds and the boot test need:

```sh
sudo apt-get install uidmap qemu-system-x86 ovmf
```

## First build

Commands default to `./image.toml`, or accept one explicit configuration path:

```sh
crampon validate examples/minimal.toml
crampon validate --json examples/minimal.toml
crampon build examples/minimal.toml
```

Validation is offline, unprivileged, and does not change anything. A build
repeats the same validation and then checks the host. Run with `sudo`, a
build hands the published output back to the invoking user; run as root
without `sudo` (for example in a container), to the owner of the directory it
is published into. Crampon refuses an existing output directory and has no
overwrite option.
