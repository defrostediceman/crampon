# crampon

Crampon builds Alpine Linux VM disk images from declarative TOML. It is a
small, static Go frontend around a pinned `alpine-make-vm-image` backend, with
strict validation, UEFI/GRUB boot configuration, safe artifact publication,
and build provenance.

```sh
crampon validate examples/minimal.toml
sudo crampon build examples/minimal.toml
```

A successful build produces a fresh artifact directory containing the disk
image, `manifest.json`, and `SHA256SUMS`. Version 1 targets Linux x86_64 hosts
and Alpine x86_64 guests using GPT, UEFI, GRUB, and an ext4 root filesystem.

## Documentation

- [Installation and host requirements](docs/installation.md)
- [Configuration reference](docs/configuration.md)
- [Alpine repositories, releases, and kernels](docs/repositories-and-kernels.md)
- [Build and first-boot hooks](docs/hooks.md)
- [Security model](docs/security.md)
- [Troubleshooting](docs/troubleshooting.md)
- [Architecture](docs/architecture.md)
- [Development and dependency updates](docs/development.md)

Runnable configurations are available in [`examples/`](examples/), including
minimal, SSH, and retryable first-boot images.

## License

Crampon is MIT licensed. The embedded backend retains its own MIT notice and
provenance under `third_party/alpine-make-vm-image/`.
