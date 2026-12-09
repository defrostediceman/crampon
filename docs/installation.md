# Installation

Crampon runs on Linux, x86_64 (`amd64`) or aarch64 (`arm64`). On macOS or
Windows, use [the container image](container.md) in a Linux VM, or the
[GitHub Action](github-action.md).

## Release binary

Download the binary for your architecture and the checksums, check them and
install the binary:

```sh
(set -eu
 arch=$(uname -m | sed 's/^x86_64$/amd64/;s/^aarch64$/arm64/')
 base=https://github.com/defrostediceman/crampon/releases/latest/download
 tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
 cd "$tmp"
 curl -fsSLO "$base/crampon-linux-$arch"
 curl -fsSLO "$base/checksums.txt"
 sha256sum --check --ignore-missing checksums.txt
 install -D -m 0755 "crampon-linux-$arch" ~/.local/bin/crampon)
```

This installs to `~/.local/bin` (make sure it is on your `PATH`), which needs
no root and works where `/usr` is read-only. For every user, install to `/usr/local/bin` with `sudo` instead.
`latest` is the newest final release; for a pre-release, replace
`latest/download` with `download/<tag>`, such as `download/v0.2.0-rc.3`. To
check the release's signatures and provenance as well, see
[Verifying releases](verification.md).

The binary is static and has no runtime dependencies.

## From source

```sh
git clone https://github.com/defrostediceman/crampon.git
cd crampon
just check
just install                   # /usr/local/bin/crampon
just install /opt/crampon/bin
```

## Updating

```sh
crampon update
```

It downloads the newest release for this architecture from GitHub, checks its
checksum and that its Sigstore signature comes from Crampon's release workflow
for that tag, and replaces the binary. A final release is updated to the next
final release; a pre-release to the newest release of either kind. A
root-owned binary is replaced with `sudo`, once it has been checked.

## Host requirements

A build needs no image tools on the host. It installs `mkfs.ext4`,
`mkfs.fat`, `mcopy`, `sfdisk` and `qemu-img` from Alpine into a private root,
checked with Alpine's signing keys, and runs them from there, so every host
builds with the same versions. `crampon test` installs QEMU and its firmware
the same way. Nothing is mounted on the host and no block device is used.

A build needs network access to the Alpine mirror and to
`gitlab.alpinelinux.org`, which serves the pinned `apk.static`.

It runs as root, or rootless with:

- `newuidmap` and `newgidmap` (`uidmap` on Debian and Ubuntu, `shadow-utils`
  elsewhere);
- at least 65536 subordinate user and group IDs for the user in `/etc/subuid`
  and `/etc/subgid`, which most distributions add for each user;
- unprivileged user namespaces. Ubuntu 23.10 and later restrict them through
  AppArmor (`kernel.apparmor_restrict_unprivileged_userns=1`): build with
  `sudo` there, or allow them.

Crampon checks these before it downloads anything, and never installs host
packages or runs `sudo` itself.

## Package cache

Downloaded packages are kept in `$XDG_CACHE_HOME/crampon/apk` (normally
`~/.cache/crampon/apk`, or `/root/.cache/crampon/apk` under `sudo`), so
rebuilds fetch only the package indexes. apk still checks every cached package
against the freshly fetched, signed index. `--no-cache` neither uses nor fills
it; delete the directory to empty it.

## Other architectures

A host builds images for its own architecture natively. For the other one
(`image.arch = "aarch64"` on x86_64, or the reverse), the guest's programs,
such as package scripts, `mkinitfs` and hooks, run through QEMU user-mode
emulation. That needs a statically linked emulator registered with
binfmt_misc with the `F` flag, so it works inside the build's chroot:

```sh
sudo apt-get install qemu-user-static   # Debian and Ubuntu that still have it
sudo apt-get install qemu-user-binfmt   # newer Debian and Ubuntu
sudo dnf install qemu-user-static       # Fedora
```

Crampon checks for it before building. An emulated build takes about three
times as long and produces the same image.

## First build

Commands take one configuration path and default to `./image.toml`:

```sh
crampon validate examples/minimal.toml   # offline, changes nothing; --json for tools
crampon build examples/minimal.toml
crampon test examples/minimal.toml
```

A build refuses an existing output directory. Run with `sudo`, it hands the
output to the invoking user; run as root without `sudo` (in a container, for
example), to the owner of the directory it is published into.
