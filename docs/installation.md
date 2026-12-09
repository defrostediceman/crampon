# Installation

Crampon runs on Linux, x86_64 (`amd64`) or aarch64 (`arm64`). On macOS or
Windows, use [the container image](container.md) in a Linux VM, or the
[GitHub Action](github-action.md).

## Release binary

GitHub CLI can download the correct release, verify its build provenance and
install it directly, without an installer script:

```sh
(set -eu
 test "$(uname -s)" = Linux
 arch=$(uname -m | sed 's/^x86_64$/amd64/;s/^aarch64$/arm64/')
 tag=$(gh release view -R defrostediceman/crampon --json tagName -q .tagName)
 tmp=$(mktemp); trap 'rm -f "$tmp"' EXIT
 gh release download "$tag" -R defrostediceman/crampon \
   -p "crampon-linux-$arch" -O "$tmp"
 gh attestation verify "$tmp" -R defrostediceman/crampon \
   --signer-workflow defrostediceman/crampon/.github/workflows/release.yaml \
   --source-ref "refs/tags/$tag"
 sudo install -m 0755 "$tmp" /usr/local/bin/crampon)
```

This requires `gh auth login`; only the final `install` runs under `sudo`.
Change the last path to choose another destination. The provenance check
cryptographically verifies the downloaded binary's digest, release workflow
and exact tag. To use checksum verification instead:

```sh
arch=amd64   # or arm64
curl -LO https://github.com/defrostediceman/crampon/releases/latest/download/crampon-linux-$arch
curl -LO https://github.com/defrostediceman/crampon/releases/latest/download/checksums.txt
sha256sum --check --ignore-missing checksums.txt
sudo install -m 0755 crampon-linux-$arch /usr/local/bin/crampon
```

The binary is static and has no runtime dependencies. Releases also include
keyless Sigstore signatures and signed build provenance; see
[Verifying releases](verification.md) for verification that does not trust the
checksum and binary merely because they came from the same download location.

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

The updater asks `gh` for the latest final GitHub release, downloads the binary
for the current architecture, and checks its digest and provenance. It replaces
a user-owned executable atomically; for a root-owned installation it asks
`sudo` to install only the already-verified file. This lets `gh` run as the
logged-in user and preserves the executable's mode. Run `gh auth login` first.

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
