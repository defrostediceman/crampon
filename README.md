# crampon

Crampon builds Alpine Linux VM disk images from declarative TOML. It is a
single static Go binary with strict validation, UEFI/GRUB boot configuration,
safe output handling, and a record of how each image was built.

Its image backend follows [`alpine-make-vm-image`](https://github.com/alpinelinux/alpine-make-vm-image)
step by step, but never attaches or mounts the image: the root file system is
built in a directory inside private namespaces and the disk is assembled from
it. Builds need no NBD module and no image tools on the host (they are
installed from Alpine for each build), run without root where the host allows
user namespaces, and cannot leave mounts or block devices behind.

```sh
crampon validate examples/minimal.toml
crampon build examples/minimal.toml       # rootless, or with sudo
crampon test examples/minimal.toml        # boot it with QEMU from Alpine
```

In GitHub Actions, the repository's action builds and boot-tests an image on
an Ubuntu runner; see [docs/github-action.md](docs/github-action.md). A
container image runs builds under Podman or Docker; see
[docs/container.md](docs/container.md).

A successful build produces a fresh artefact directory containing the disk
image, `manifest.json`, and `SHA256SUMS`. Images use GPT, UEFI, GRUB, and an
ext4 root filesystem, in qcow2, raw, vmdk, vhdx, vhd or vdi format, and can
grow their root file system to fill the disk at boot. The same configuration
can instead produce an OCI container image (`image.format = "oci"`) for
Podman, Docker and other container runtimes.

| Build host | Images |
| --- | --- |
| Linux x86_64 | x86_64; aarch64 through QEMU user-mode emulation (binfmt_misc) |
| Linux aarch64 | aarch64; x86_64 through QEMU user-mode emulation (binfmt_misc) |
| macOS, Windows | through the [container image](docs/container.md) in a Linux VM (untested) or the GitHub Action |

## Documentation

- [Installation and host requirements](docs/installation.md)
- [Configuration reference](docs/configuration.md)
- [Alpine repositories, releases, and kernels](docs/repositories-and-kernels.md)
- [Build and first-boot hooks](docs/hooks.md)
- [Security model](docs/security.md)
- [Troubleshooting](docs/troubleshooting.md)
- [Boot testing](docs/testing.md)
- [GitHub Action](docs/github-action.md)
- [Container image](docs/container.md)
- [Architecture](docs/architecture.md)
- [Development and dependency updates](docs/development.md)

Runnable configurations are available in [`examples/`](examples/), including
minimal, SSH, and retryable first-boot images.

## Licence

Crampon is available under the MIT licence. The vendored `alpine-make-vm-image`
reference retains its own MIT notice and source details under
`third_party/alpine-make-vm-image/`.
