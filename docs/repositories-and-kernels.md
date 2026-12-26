# Repositories and kernels

## Alpine

```toml
[alpine]
branch = "v3.25"                                   # required: a stable branch, "edge" or "latest-stable"
mirror = "https://dl-cdn.alpinelinux.org/alpine"   # the default; HTTPS only
repositories = ["main", "community"]               # default ["main"]
packages = ["curl", "example-agent=1.2.3-r0"]      # a name, or an exact version
```

- Point releases such as `v3.25.1` are rejected. `latest-stable` is resolved
  at build time and recorded in `manifest.json`.
- `main` is required; `testing` is allowed on `edge` only.
- Packages are resolved at build time. Crampon adds what its features need,
  and `manifest.json` lists every installed package.

## Other package repositories

To install packages that are not Alpine's, such as your own, name their
repository and the public key that signs it:

```toml
[alpine]
packages = ["nginx"]

[[alpine.extra_repositories]]
url = "https://nginx.org/packages/alpine/v3.25/main"   # HTTPS only
key_file = "nginx_signing.rsa.pub"                     # beside the configuration
```

- The URL is what you would add to `/etc/apk/repositories`, without the
  architecture. The machine keeps it, so `apk upgrade` updates these packages too.
- Keep the key's file name as its publisher gives it, since `apk` looks it up by
  name.
- Get the key from its publisher over HTTPS, and check it. The key can sign any
  package, and packages run scripts as root, so add only repositories you trust.
- If two repositories have a package, `apk` installs the newer version. An exact
  version, such as `nginx=1.30.9-r1`, picks one, and `apk upgrade` then keeps it.
- To move the machine to a new Alpine release, change the release in this URL too.

A repository that needs a login is not supported: the login would be left in the
image.

## Kernel

```toml
[kernel]
flavour = "virt"                                  # the default; or lts, stable or rpi
version = "latest"                                # the default; or an exact version, "7.3.7-r1"
initramfs_features = ["nvme", "scsi", "virtio"]   # the default
```

With `system.physical`, [the defaults differ](physical.md#what-it-changes).

`virt` is the small kernel for virtual machines and the only one with the
virtio console built in. `rpi` makes the image one for a
[Raspberry Pi](raspberry-pi.md): it implies `image.arch = "aarch64"` and
`system.physical = true`. An exact version that is not available fails the
build. Boot tests mostly cover `linux-virt` on the current stable branch.
