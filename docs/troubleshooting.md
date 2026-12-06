# Troubleshooting

## Rootless build is not possible

Without root, Crampon builds in a user namespace. If the host cannot provide
one, the build stops before downloading anything and says why: `newuidmap` or
`newgidmap` missing, no subordinate ID range of 65536 for the user in
`/etc/subuid` or `/etc/subgid`, or user namespaces disabled or restricted
(Ubuntu 23.10 and later restrict them through AppArmor). Fix the cause, or
build as root:

```sh
sudo crampon build image.toml
```

Crampon does not invoke `sudo` itself.

## Missing host utilities

Before building, Crampon reports every required command it cannot find in
`/usr/sbin`, `/usr/bin`, `/sbin` or `/bin`, and an `mkfs.ext4` too old to build
from a directory. See [installation.md](installation.md) for the package list.

## Output directory already exists

Crampon has no overwrite mode. Choose another `image.output_dir`, archive the
existing artefact, or remove it deliberately before rebuilding. This protects a
successful image from a partial or accidental replacement.

## Package or kernel is unavailable

Offline validation checks syntax, not remote APK availability. Confirm that the
selected package and exact version exist for the chosen branch, architecture,
and repository set. Crampon never falls back to edge or silently removes an
exact version constraint.

## Edge testing is rejected

The `testing` repository is valid only when `alpine.branch = "edge"`. Stable
branches accept `main` and `community` only.

## Third-party repository is rejected

Arbitrary repository URLs and signing keys are outside the v1 schema. See
[repositories-and-kernels.md](repositories-and-kernels.md) for the supported
repository model.

## A failed or interrupted build

A build never attaches or mounts the image on the host. Its processes and
mounts live in private namespaces and end with the build, however it stops,
so a failed or killed build cannot leave mounts or block devices behind.
SIGINT or SIGTERM stops a build within moments; a second signal kills it at
once. Crampon then removes its work directory (`.crampon-work-*` beside the
output directory). Only if Crampon itself is killed with SIGKILL can that
directory remain; a rootless build's directory may contain files owned by
subordinate IDs, which `podman unshare rm -rf <dir>` or root can remove.

## Boot testing

Builds and boot tests are separate:

```sh
just build-local
just image-build
just boot-test
```

The boot test requires QEMU and OVMF, copies the image, creates fresh firmware
variable storage, and waits for the Alpine serial login prompt. Secure Boot is
disabled for the v1 profile.
