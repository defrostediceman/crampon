# crampon

Crampon builds Alpine Linux VM disk images from declarative TOML. It is a
small, static Go frontend around a pinned copy of
[`alpine-make-vm-image`](https://github.com/alpinelinux/alpine-make-vm-image):
the upstream shell backend owns disks, partitions, filesystems, APK and cleanup;
Crampon owns strict configuration, safe staging, UEFI/GRUB configuration,
diagnostics and build records.

Version 1 deliberately supports one narrow, tested profile:

- Linux x86_64 build host and Alpine x86_64 guest
- GPT, a 512 MiB FAT32 EFI System Partition and an ext4 root filesystem
- UEFI boot through GRUB's `BOOTX64.EFI` fallback loader; no BIOS or Secure Boot
- raw and qcow2 output
- named Alpine stable branches, `latest-stable`, and `edge`
- `linux-virt`, `linux-lts`, or `linux-stable`, optionally exactly pinned
- packages, files, users, SSH keys, networking, OpenRC services and bounded hooks

## Quick start

Copy [examples/minimal.toml](examples/minimal.toml) to `image.toml`, then:

```sh
crampon validate
sudo crampon build
```

Additional fixtures demonstrate [SSH with a replace-before-use key](examples/ssh.toml)
and [retryable first-boot work](examples/first-boot.toml).

Validation is offline, unprivileged and non-mutating. Build always repeats the
same validation and performs host preflight; running `validate` first is never
required.

A successful build publishes a fresh artifact directory:

```text
dist/alpine-minimal/
├── disk.qcow2
├── manifest.json
└── SHA256SUMS
```

Crampon refuses an existing destination and has no overwrite mode. Boot a copy
of the image if first-boot behavior is enabled; keep the published base image
unbooted.

Declared users receive a build-randomised, undisclosed password. SSH password
and root login are disabled; configured users authenticate with their declared
public keys. Crampon never writes a shared known password into an image.

## Commands

```text
crampon validate [--json] [config]
crampon build [config]
crampon --help
crampon --version
```

Both operational commands default to `./image.toml`. Local source paths are
resolved relative to that file and must remain beneath its directory.

## Host requirements

Builds require root, a loaded NBD module, and these host tools:

- a POSIX shell and common userland
- `qemu-img`, `qemu-nbd`
- `sfdisk`, `blkid`, `blockdev`, mount utilities
- `mkfs.ext4`, `mkfs.fat`
- `rsync`

QEMU and OVMF are required only for the integration boot test. Crampon never
installs host packages or invokes `sudo` itself.

## Development

[`just`](https://github.com/casey/just) is the orchestration interface:

```sh
just test          # ordinary unprivileged tests
just check         # tests, vet and lint
just build-local   # static host binary in dist/
just ci            # the CI contract
just image-build   # privileged image build
just boot-test     # UEFI boot test of a built image
```

See [DEVELOPMENT.md](DEVELOPMENT.md) and [docs/architecture.md](docs/architecture.md).

Runtime and tool dependencies are pinned in `go.mod`; build-container and
GitHub Actions references are digest/commit pinned. The embedded backend is
pinned by peeled Git commit plus original/effective hashes. `just deps-verify`
re-fetches immutable inputs and checks the adapter patch, while
`just deps-update-upstream vX.Y.Z` performs the mechanical half of a reviewed
backend update. Renovate tracks Go modules, actions, images and upstream tags.

## Security model

Configuration, source files and hook scripts are trusted build inputs. Hooks run
as guest root while the image is mounted and are not a sandbox. Run builds only
on a trusted host. Crampon uses a controlled child environment and pinned APK
bootstrap/backend inputs, but stable Alpine repositories remain moving package
sets; `manifest.json` is an audit record, not a dependency lockfile.

## License

Crampon is MIT licensed. The embedded backend retains its own MIT notice and
provenance under `third_party/alpine-make-vm-image/`.
