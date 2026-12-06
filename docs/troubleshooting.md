# Troubleshooting

## Build must run as root

`validate` is intentionally unprivileged, but image construction attaches an
NBD device and mounts filesystems:

```sh
crampon validate image.toml
sudo crampon build image.toml
```

Crampon does not invoke `sudo` itself.

## NBD module is not loaded

The host must expose the Linux NBD module before a build begins. Load and
configure it according to the host distribution, then confirm that
`/sys/module/nbd` and `/dev/nbd*` exist. Crampon deliberately does not change
the set of loaded kernel modules.

## Missing host utilities

Before building, Crampon reports every required command it cannot find. Install
the distribution packages that provide QEMU image and NBD tools, disk tools,
ext4 and FAT file-system tools, mount utilities, and rsync. See
[installation.md](installation.md) for the command list.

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

## A failed build left host resources

The pinned backend handles normal failures and forwarded SIGINT/SIGTERM cleanup.
A second SIGINT or SIGTERM kills the backend at once instead of waiting up to 30
seconds for it, which skips that cleanup. A forced kill, kernel failure, or host
crash can also interrupt cleanup. Inspect mount and NBD state carefully and
detach only resources that can be positively identified as belonging to the
failed build; Crampon never guesses and detaches global devices on its own.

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
