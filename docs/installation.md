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
 install -D -m 0755 "crampon-linux-$arch" ~/.local/bin/crampon)
```

`~/.local/bin` must be on your `PATH`; use `sudo` and `/usr/local/bin` for
every user.

For a pre-release, replace `latest/download` with `download/<tag>`. To check
signatures and provenance too, see [verifying releases](verification.md).

## Fedora RPM

Each release has an RPM for x86_64 and aarch64, which installs
`/usr/bin/crampon`:

```sh
version=0.7.1   # the release, without the "v"
sudo dnf install "https://github.com/defrostediceman/crampon/releases/download/v$version/crampon-$version-1.$(uname -m).rpm"
```

From v0.6.1 the RPMs are signed with a hybrid post-quantum OpenPGP key,
ML-DSA-65+Ed25519, shared by defrostediceman's packages. It needs Fedora 45
or later. Import it once, and `dnf` then checks every RPM against it:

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

- Installing a local RPM file checks nothing by default. Add
  `--setopt=localpkg_gpgcheck=1` to make `dnf` refuse an unsigned or altered
  one.
- The RPMs are also signed with Sigstore like the binaries; see
  [verifying releases](verification.md).
- To update, install the newer RPM: `crampon update` leaves an RPM's binary
  alone.

## systemd-sysext image

For an image-based host such as Fedora bootc, where `/usr` is read-only, each
release has a
[systemd-sysext](https://www.freedesktop.org/software/systemd/man/latest/systemd-sysext.html)
image for x86_64 and aarch64: `crampon-X.Y.Z-x86-64.raw` and
`crampon-X.Y.Z-arm64.raw`. It adds `/usr/bin/crampon` and suits any
distribution.

[systemd-sysupdate](https://www.freedesktop.org/software/systemd/man/latest/systemd-sysupdate.html)
installs it and keeps it up to date, with systemd 257 or newer. It downloads
with `systemd-pull`, which Fedora packages in `systemd-container`: install that
first where it's missing.

```sh
arch=$(uname -m | sed 's/^x86_64$/x86-64/;s/^aarch64$/arm64/')
sudo mkdir -p /etc/sysupdate.crampon.d /var/lib/extensions.d /var/lib/extensions
sudo tee /etc/sysupdate.crampon.d/crampon.transfer > /dev/null <<EOF
[Transfer]
Verify=no

[Source]
Type=url-file
Path=https://github.com/defrostediceman/crampon/releases/latest/download/
MatchPattern=crampon-@v-$arch.raw

[Target]
Type=regular-file
Path=/var/lib/extensions.d/
MatchPattern=crampon-@v-$arch.raw
CurrentSymlink=/var/lib/extensions/crampon.raw
InstancesMax=2
EOF
sudo /usr/lib/systemd/systemd-sysupdate -C crampon update
sudo systemd-sysext refresh
```

- To update, run the last two commands again. `crampon update` leaves a
  sysext image's binary alone.
- To merge the image at every boot, run
  `sudo systemctl enable systemd-sysext.service`.
- The image is checked against the release's `SHA256SUMS`. To have the
  signature of that file checked too, see
  [below](#check-the-sysext-images-signature).
- To install one release by hand instead, download its image to
  `/var/lib/extensions/crampon.raw` and refresh.
- To remove it, delete `/etc/sysupdate.crampon.d`,
  `/var/lib/extensions/crampon.raw` and the images in
  `/var/lib/extensions.d`, and refresh again.

The image holds only the binary: see [host requirements](#host-requirements)
for what the host needs.

### Check the sysext image's signature

Releases after v0.7.0 sign `SHA256SUMS` with an OpenPGP key that
systemd-sysupdate can check. Fetch the public key, and compare its
fingerprint:

```sh
curl -fsSLo /tmp/sums-key.asc \
  https://raw.githubusercontent.com/defrostediceman/actions/main/SUMS-GPG-KEY-defrostediceman
gpg --show-keys --with-colons /tmp/sums-key.asc | awk -F: '/^fpr:/ {print $10; exit}'
# 8C6B7F56D40A521D14B12B90A119E03F2C621DB5
```

Then trust it on this host, and turn the check on:

```sh
gpg --dearmor < /tmp/sums-key.asc | sudo tee -a /etc/systemd/import-pubring.pgp > /dev/null
sudo sed -i 's/^Verify=no$/Verify=yes/' /etc/sysupdate.crampon.d/crampon.transfer
```

An update then fails unless the release is signed with that key, so do this
once a release after v0.7.0 is the latest.

- If you keep keys of your own in `/etc/systemd/import-pubring.gpg`, add them
  to the new file too: systemd reads it in place of that one.
- Before systemd 262 the file is `/etc/systemd/import-pubring.gpg`, which
  replaces the keyring that comes with systemd.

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

Two changes of the releases' signing identity stop an older Crampon from
updating itself, with an error that no identity matched:

- v0.2.0 cannot verify any later release.
- v0.6.1 and older cannot verify releases after v0.7.0.

Install the [newest release](#release-binary) by hand once, and check it as
[verifying releases](verification.md) shows. A workflow that pins an older
Crampon action and a newer `version` needs the newer action too.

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
the restriction is enabled.

Crampon checks the namespace, subordinate-ID and `/dev/fuse` prerequisites
before downloading anything. It also verifies that the FUSE mount preserves
arbitrary guest IDs before installing the guest.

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

## First build

Commands take one configuration path, by default `./image.toml`:

```sh
crampon validate examples/minimal.toml   # offline; --json for tools
crampon build examples/minimal.toml
crampon build --container examples/minimal.toml  # use Podman or Docker
crampon test examples/minimal.toml
```

A build refuses an existing output directory. Under `sudo`, the output is
handed to the invoking user.
