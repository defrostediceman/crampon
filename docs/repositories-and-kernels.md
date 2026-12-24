# Repositories and kernels

## Alpine

```toml
[alpine]
branch = "v3.25"                                   # a stable branch, "edge" or "latest-stable"
mirror = "https://dl-cdn.alpinelinux.org/alpine"   # the default; HTTPS only
repositories = ["main", "community"]               # default ["main"]
packages = ["curl", "example-agent=1.2.3-r0"]      # a name, or an exact version
```

- Point releases such as `v3.25.1` are rejected. `latest-stable` is resolved
  at build time and recorded in `manifest.json`; it cannot resolve below the
  `v3.25` branch trusted by this Crampon release. Select an older branch
  explicitly when it is intentional.
- `main` is required; `testing` is allowed on `edge` only. Third-party
  repositories are not supported, though a build hook can add them.
- Packages are resolved at build time. Crampon adds what its features need,
  and `manifest.json` lists every installed package.

## Kernel

```toml
[kernel]
flavour = "virt"                          # virt, lts, stable or rpi
version = "latest"                        # or an exact version, "7.3.7-r1"
initramfs_features = ["scsi", "virtio"]
```

`virt` is the small kernel for virtual machines and the only one with the
virtio console built in. `rpi` makes the image one for a
[Raspberry Pi](raspberry-pi.md). An exact version that is not available fails the
build. Boot tests mostly cover `linux-virt` on the current stable branch.
