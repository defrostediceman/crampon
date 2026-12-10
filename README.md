# crampon

Crampon builds Alpine Linux images from one TOML file: bootable VM disks
(qcow2, raw, vmdk, vhdx, vhd, vdi) or OCI container images.

[Install](docs/installation.md) the static binary, then:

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

[services]
default = ["nginx"]
```

- One static binary. The host needs no image tools, QEMU or loop devices:
  everything comes from Alpine, signature-checked, for each build.
- Nothing is mounted on the host. Builds run in private namespaces, rootless
  where the host allows it.
- x86_64 and aarch64, natively or cross-built.
- Users, SSH keys, files, networking, services, build and first-boot hooks,
  root growth, cloud-init or tiny-cloud, systemd-vmspawn credentials.
- Each image comes with a `manifest.json` recording how it was built.

It follows [`alpine-make-vm-image`](https://github.com/alpinelinux/alpine-make-vm-image)
step by step, without attaching or mounting the image.

Crampon does not execute that upstream script. It does vendor and embed a
pinned copy in `third_party/alpine-make-vm-image/` as an active dependency: the
copy supplies the Alpine signing keys and pinned `apk.static` bootstrap, records
their provenance, and is the reference used to test the native backend for
behavioural parity.

## Documentation

Getting started: [installation](docs/installation.md),
[verifying releases](docs/verification.md),
[troubleshooting](docs/troubleshooting.md).

Building images: [configuration](docs/configuration.md),
[repositories and kernels](docs/repositories-and-kernels.md),
[hooks](docs/hooks.md), [boot testing](docs/testing.md).

Running Crampon: [GitHub Action](docs/github-action.md),
[container](docs/container.md).

Internals: [security](docs/security.md),
[architecture](docs/architecture.md), [development](docs/development.md).

More configurations are in [`examples/`](examples/), including an
[XFCE desktop image](examples/desktop.toml).

## Licence

MIT. The vendored `alpine-make-vm-image` reference keeps its own MIT notice in
`third_party/alpine-make-vm-image/`.
