# Alpine releases, repositories, and kernels

## Selecting an Alpine release

Set `alpine.branch` to a named stable branch, edge, or the floating stable
selector:

```toml
[alpine]
branch = "v3.25" # also v3.24, v3.23, edge, or latest-stable
```

Named branches stay on that branch. Point releases such as `v3.25.1` are
rejected because repositories are organised by release branch.

`latest-stable` is resolved once at build time using release metadata from the
configured mirror. The resolved named branch and metadata digest are recorded
in `manifest.json`; the guest repository file never retains the floating alias.

Use a different image name or output directory for each parallel release
build, because Crampon never overwrites an existing artifact directory.

## Official repositories

Stable branches support `main` and `community`:

```toml
[alpine]
branch = "v3.25"
mirror = "https://dl-cdn.alpinelinux.org/alpine"
repositories = ["main", "community"]
```

Edge additionally supports `testing`:

```toml
[alpine]
branch = "edge"
repositories = ["main", "community", "testing"]
packages = ["package-from-testing"]
```

`main` is mandatory, repository names must be unique, and `testing` is rejected
for stable branches. Crampon generates final URLs from the HTTPS mirror,
resolved branch, and repository names.

Arbitrary third-party repository URLs and signing keys are not supported by the
v1 schema. A trusted build hook can modify APK configuration as an escape hatch,
but that is not the declarative, verified repository model. First-class support
requires explicit repository URLs, snapshotted trust keys, manifest provenance,
and conflict tests.

## Packages

Packages are ordinary APK names or exact APK requests:

```toml
[alpine]
packages = [
  "ca-certificates",
  "curl",
  "example-agent=1.2.3-r0",
]
```

Conflicting requests for one package are rejected. Kernel packages must be
selected through `[kernel]`. APK owns dependency resolution and availability is
checked during the build, not during offline validation.

Crampon automatically adds GRUB packages, `tzdata` for non-UTC timezones, and
OpenSSH when SSH is enabled. The final installed package inventory is recorded
in `manifest.json`.

## Kernel variants

Select a package family independently from its version policy:

```toml
[kernel]
flavour = "virt"       # virt, lts, or stable
version = "latest"     # or an exact APK version such as "7.3.7-r1"
initramfs_features = ["scsi", "virtio"]
```

The flavours map to `linux-virt`, `linux-lts`, and `linux-stable`. `latest`
means the version available from the selected Alpine repositories. An exact
version is constrained during the initial APK installation and verified against
the final package inventory; an unavailable combination fails rather than
silently floating or mixing branches.

Not every kernel family exists in every Alpine branch. Crampon v1 accepts all
three variants, while the release's real UEFI boot qualification currently
covers Alpine v3.25 with `linux-virt`. Treat other branch/flavour combinations
as requiring integration qualification for your environment.
