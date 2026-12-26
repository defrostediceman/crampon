# Installation

Crampon runs on Linux, x86_64 (`amd64`) or aarch64 (`arm64`). Elsewhere, use
[the container image](container.md) in a Linux VM or the
[GitHub Action](github-action.md).

## Release binary

```sh
(set -eu
 arch=$(uname -m | sed 's/^x86_64$/amd64/;s/^aarch64$/arm64/')
 base=https://github.com/defrostediceman/crampon/releases/latest/download
 tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
 cd "$tmp"
 curl -fsSLO "$base/crampon-linux-$arch"
 curl -fsSLO "$base/checksums.txt"
 sha256sum --check --ignore-missing checksums.txt
 sudo install -D -m 0755 "crampon-linux-$arch" /usr/local/bin/crampon)
```

Without root, install to `~/.local/bin` instead; `sudo crampon flash` then needs
the full path. To check signatures and provenance too, see
[verifying releases](verification.md).

## First image

```sh
crampon new    # a few questions, then it offers to build the image
crampon test   # boot a copy and wait for the login prompt
```

`crampon new` writes `image.toml`, which the other commands read by default, and
the image goes to `dist/<name>`. Remove that directory before you build again, or
set another `image.output_dir`.

### Run it

Attach `dist/<name>/disk.qcow2` to a virtual machine with **UEFI** firmware: with
BIOS, nothing starts. With systemd 260 or newer and QEMU, for example:

```sh
systemd-vmspawn --image=dist/alpine/disk.qcow2 --image-format=qcow2 --network-user-mode
```

- If you gave an SSH key, log in with `ssh operator@ADDRESS`, then `doas sh`.
  For `systemd-vmspawn`, this prints the address:
  `machinectl --user show disk.qcow2 -p SSHAddress --value`.
- If you chose a root shell at the screen, it is there without a password.

`crampon --help` lists the commands, and `crampon COMMAND --help` their options.
Next: [configuration](configuration.md), [examples](../examples/),
[USB drives and physical machines](physical.md), [Raspberry Pi](raspberry-pi.md).

## Fedora RPM

The RPMs, for x86_64 and aarch64, need Fedora 45 or later: they are signed with a
hybrid post-quantum OpenPGP key, ML-DSA-65+Ed25519. Import it once:

```sh
curl -fsSLo /tmp/RPM-GPG-KEY-defrostediceman \
  https://raw.githubusercontent.com/defrostediceman/crampon/main/packaging/RPM-GPG-KEY-defrostediceman
sudo rpm --import /tmp/RPM-GPG-KEY-defrostediceman
rpm -q gpg-pubkey --qf '%{version} %{summary}\n' | grep defrostediceman
```

The last line must print this fingerprint:

```text
e3319381aa1f348d60172dd3b390925606d84e2cd2b8793b439f6918ef6ebb26
```

Then install the newest release:

```sh
version=$(curl -fsSLo /dev/null -w '%{url_effective}' https://github.com/defrostediceman/crampon/releases/latest | sed 's|.*/v||')
sudo dnf install --setopt=localpkg_gpgcheck=1 \
  "https://github.com/defrostediceman/crampon/releases/download/v$version/crampon-$version-1.$(uname -m).rpm"
```

- Keep `localpkg_gpgcheck=1`: without it, `dnf` does not check the signature of
  an RPM given by its address.
- To update, run the second block again: `crampon update` leaves an RPM's binary
  alone.

## systemd-sysext image

For an image-based host such as Fedora bootc, where `/usr` is read-only, see
[systemd-sysext image](sysext.md).

## From source

```sh
git clone https://github.com/defrostediceman/crampon.git
cd crampon
just install                   # /usr/local/bin/crampon, or: just install DIR
```

Building from source needs `just` and Podman; Go runs in the pinned builder
container rather than on the host.

## Updating

`crampon update` replaces the binary with the newest release after checking
its checksum and Sigstore signature. A final release follows final releases; a
pre-release follows the newest of either kind. It never downgrades, and
refuses to replace a build from source.

If it says that no identity matched, install the [newest release](#release-binary)
by hand once.

For a pre-release, replace `latest/download` with `download/<tag>` in the
[install commands](#release-binary).

## Host requirements

The host needs no image tools: a build installs them, and `crampon test`
installs QEMU, from Alpine into a private root. It needs network access to the
Alpine mirror and `gitlab.alpinelinux.org`.

It runs as root, or rootless with unprivileged user namespaces and either:

- `newuidmap`, `newgidmap` (`uidmap` or `shadow-utils`) and 65536 subordinate
  IDs in `/etc/subuid` and `/etc/subgid`; or
- a usable `/dev/fuse`. Crampon then installs `fuse-overlayfs` from Alpine and
  records guest ownership in extended attributes while it builds.

Subordinate IDs are preferred. The FUSE path is an automatic fallback and
needs a backing file system that supports user extended attributes. Ubuntu
23.10 and later restrict unprivileged user namespaces; build with `sudo` when
the restriction is enabled. The output still belongs to you.

## Package cache

Packages are cached in `$XDG_CACHE_HOME/crampon/apk` (normally
`~/.cache/crampon/apk`) and checked against the freshly fetched, signed index.
`--no-cache` bypasses it.

## Other architectures

Building for the other architecture runs the guest's programs through a static
QEMU user-mode emulator registered with binfmt_misc's `F` flag:

```sh
sudo apt-get install qemu-user-binfmt   # Debian and Ubuntu (qemu-user-static on older)
sudo dnf install qemu-user-static       # Fedora
```

An emulated build takes about three times as long and produces the same image.
