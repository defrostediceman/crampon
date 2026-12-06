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

## Installing image tools fails

Each build installs its image tools from the configured Alpine mirror's `main`
and `community` repositories for the build's branch. A failure in the
"Installing image tools" step is a mirror or network problem: check that the
mirror is reachable and serves both repositories.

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

Arbitrary repository URLs and signing keys are outside the configuration
schema. See [repositories-and-kernels.md](repositories-and-kernels.md) for the
supported repository model.

## A failed or interrupted build

A build never attaches or mounts the image on the host. Its processes and
mounts live in private namespaces and end with the build, however it stops,
so a failed or killed build cannot leave mounts or block devices behind.

SIGINT, SIGTERM or SIGHUP (closing the terminal) stops a build within moments
and removes its work directory (`.crampon-work-*` beside the output
directory). A second signal ends Crampon at once, as SIGKILL does. The build
then notices, stops and removes the image's root file system by itself, but
the rest of the work directory (staged inputs, a few megabytes) remains;
remove it with `rm -r`.

## Boot testing

Builds and boot tests are separate:

```sh
just build-local
just image-build
just boot-test
```

`just boot-test` runs `crampon test`, which installs QEMU and UEFI firmware
from Alpine, boots a copy of the image with fresh firmware variables and waits
for the Alpine serial login prompt; see [testing.md](testing.md). Secure Boot is
not supported.
