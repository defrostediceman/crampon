# crampon

Crampon builds Alpine Linux images from one TOML file: bootable VM disks
(qcow2, raw, vmdk, vhdx, vhd, vdi) or OCI container images.

```sh
(set -eu; test "$(uname -s)" = Linux; arch=$(uname -m | sed 's/^x86_64$/amd64/;s/^aarch64$/arm64/'); tag=$(gh release view -R defrostediceman/crampon --json tagName -q .tagName); tmp=$(mktemp); trap 'rm -f "$tmp"' EXIT; gh release download "$tag" -R defrostediceman/crampon -p "crampon-linux-$arch" -O "$tmp"; gh attestation verify "$tmp" -R defrostediceman/crampon --signer-workflow defrostediceman/crampon/.github/workflows/release.yaml --source-ref "refs/tags/$tag"; sudo install -m 0755 "$tmp" /usr/local/bin/crampon)
```

```sh
crampon build image.toml   # rootless, or with sudo
crampon test image.toml    # boot it and wait for the login prompt
crampon update             # verified update from the latest GitHub release
```

```toml
schema_version = 1

[image]
name = "web"

[alpine]
branch = "v3.25"
packages = ["nginx"]

[boot]
serial_console = true

[services]
default = ["nginx"]
```

- One static binary. The host needs no image tools, QEMU or loop devices:
  everything is installed from Alpine, signature-checked, for each build.
- Nothing is mounted on the host. Builds run in private namespaces, rootless
  where the host allows it, and leave nothing behind.
- x86_64 and aarch64, natively or cross-built.
- Users, SSH keys, files, networking, services, build and first-boot hooks,
  root growth, cloud-init or tiny-cloud, systemd-vmspawn credentials.
- Each image comes with a `manifest.json` recording how it was built.

It follows [`alpine-make-vm-image`](https://github.com/alpinelinux/alpine-make-vm-image)
step by step, without attaching or mounting the image.

## Documentation

- [Installation](docs/installation.md)
- [Verifying releases](docs/verification.md)
- [Configuration](docs/configuration.md)
- [Repositories and kernels](docs/repositories-and-kernels.md)
- [Hooks](docs/hooks.md)
- [Boot testing](docs/testing.md)
- [GitHub Action](docs/github-action.md)
- [Running in a container](docs/container.md)
- [Security](docs/security.md)
- [Troubleshooting](docs/troubleshooting.md)
- [Architecture](docs/architecture.md)
- [Development](docs/development.md)

More configurations are in [`examples/`](examples/).

## Licence

MIT. The vendored `alpine-make-vm-image` reference keeps its own MIT notice in
`third_party/alpine-make-vm-image/`.
