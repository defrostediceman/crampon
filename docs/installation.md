# Installation

## Release binary

Crampon v1 supports Linux x86_64 build hosts. Download the binary and checksum
file from the [latest GitHub release](https://github.com/defrostediceman/crampon/releases/latest):

```sh
curl -LO https://github.com/defrostediceman/crampon/releases/latest/download/crampon-linux-amd64
curl -LO https://github.com/defrostediceman/crampon/releases/latest/download/checksums.txt
sha256sum --check --ignore-missing checksums.txt
chmod +x crampon-linux-amd64
sudo install -m 0755 crampon-linux-amd64 /usr/local/bin/crampon
```

The release executable is built with CGO disabled and has no dynamic runtime
dependency.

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

Building an image requires root, a loaded Linux NBD module, and these host
utilities:

- a POSIX shell and common userland
- `qemu-img` and `qemu-nbd`
- `sfdisk`, `blkid`, and `blockdev`
- mount and unmount utilities
- `mkfs.ext4` and `mkfs.fat`
- `rsync`

Crampon checks these requirements before downloading build inputs. It never
loads the NBD module, installs host packages, or invokes `sudo` itself.

QEMU system emulation and OVMF firmware are required only for the integration
boot test, not for ordinary image creation.

## First build

Commands default to `./image.toml`, or accept one explicit configuration path:

```sh
crampon validate examples/minimal.toml
crampon validate --json examples/minimal.toml
sudo crampon build examples/minimal.toml
```

Validation is offline, unprivileged, and does not change anything. A build
repeats the same validation and then checks the host. Crampon refuses an
existing output directory and has no overwrite option.
