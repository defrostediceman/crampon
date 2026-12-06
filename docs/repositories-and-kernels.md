# Repositories and kernels

## Alpine release

```toml
[alpine]
branch = "v3.25"   # a stable branch, "edge", or "latest-stable"
```

A named branch stays on that branch; point releases such as `v3.25.1` are
rejected, because repositories are organised by branch. `latest-stable` is
resolved once per build from the mirror's release data; the guest gets the
resolved branch, and `manifest.json` records it.

## Repositories

```toml
[alpine]
branch = "v3.25"
mirror = "https://dl-cdn.alpinelinux.org/alpine"   # the default; HTTPS only
repositories = ["main", "community"]               # default ["main"]
```

`main` is required. `community` is optional, and some features need it
(`system.grow_root`, `cloud.init = "cloud-init"`). `testing` is allowed on
`edge` only. Third-party repositories and signing keys are not supported; a
build hook can add them, outside Crampon's checks.

## Packages

```toml
[alpine]
packages = ["curl", "example-agent=1.2.3-r0"]   # a name, or an exact version
```

apk resolves dependencies; whether a package exists is only known when the
image is built. The kernel is chosen through `[kernel]`, not here. Crampon adds
what its features need (GRUB, `tzdata`, `openssh-server`, and so on), and
`manifest.json` lists every installed package.

## Kernel

```toml
[kernel]
flavour = "virt"                          # virt, lts or stable
version = "latest"                        # or an exact version, "7.3.7-r1"
initramfs_features = ["scsi", "virtio"]
```

The flavours are `linux-virt`, `linux-lts` and `linux-stable`; `virt` is the
small one for virtual machines and the only one with the virtio console built
in. An exact version is pinned when the kernel is installed and checked in the
finished image; if it is not available the build fails rather than taking
another. Boot tests cover `linux-virt` on the current stable branch.
