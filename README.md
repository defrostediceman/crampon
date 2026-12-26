# crampon

Crampon builds Alpine Linux images from one TOML file: disks for VMs with UEFI
firmware (qcow2, raw, vmdk, vhdx, vhd, vdi), USB drives and SD cards, live ISOs,
unified kernel images or OCI container images.

[Install](docs/installation.md) the static binary, then:

```sh
crampon new                     # answer a few questions to write image.toml
crampon build image.toml        # rootless, or with sudo
crampon test image.toml         # boot it and wait for the login prompt
sudo crampon flash image.toml   # write it to a USB drive or SD card (raw or iso)
crampon update                  # verified update from the latest GitHub release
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

[boot]
console_autologin = true # a root shell for anyone at the console
```

- One static binary. The host needs no image tools, QEMU or loop devices:
  everything comes from Alpine, signature-checked, for each build.
- Nothing is mounted on the host. Builds run in private namespaces, rootless
  where the host allows it.
- x86_64 and aarch64, natively or cross-built.
- Secure Boot with your own key, and USB drives that install to a machine's
  disk, encrypted if you like.
- Live ISOs that run from memory, such as a rescue disk, or keep their changes.
- Container images and kube files built in, which start without a network.
- Users, SSH keys, files, networking, services, build and first-boot hooks,
  root growth, cloud-init or tiny-cloud, systemd-vmspawn credentials.
- Each image comes with a `manifest.json` recording how it was built, and an SBOM
  for vulnerability scanners.

It follows [`alpine-make-vm-image`](https://github.com/alpinelinux/alpine-make-vm-image)
step by step, without mounting the image. A pinned copy is embedded for its
signing keys and `apk.static` pin, but [never run](docs/architecture.md#following-alpine-make-vm-image).

## Documentation

Getting started: [installation and first image](docs/installation.md),
[verifying releases](docs/verification.md),
[troubleshooting](docs/troubleshooting.md).

Building images: [configuration](docs/configuration.md),
[repositories and kernels](docs/repositories-and-kernels.md),
[hooks](docs/hooks.md), [boot testing](docs/testing.md),
[USB drives and physical machines](docs/physical.md),
[live ISOs](docs/live-iso.md), [Raspberry Pi](docs/raspberry-pi.md).

Running Crampon: [GitHub Action](docs/github-action.md),
[container](docs/container.md), [systemd-sysext image](docs/sysext.md).

Internals: [security](docs/security.md),
[architecture](docs/architecture.md), [development](docs/development.md).

More configurations are in [`examples/`](examples/), including an
[XFCE desktop image](examples/desktop.toml) and rescue disks, with
[a desktop](examples/rescue-desktop.toml) or [without](examples/rescue.toml).

## Licence

MIT. The vendored `alpine-make-vm-image` reference keeps its own MIT notice in
`third_party/alpine-make-vm-image/`.
