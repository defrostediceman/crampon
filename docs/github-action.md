# GitHub Action

The repository is also a GitHub Action. On an Ubuntu runner it gets Crampon,
builds the image from your configuration (the build brings its own image
tools), and by default boots it with `crampon test` until the login prompt
appears.

```yaml
jobs:
  image:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v7
      - id: crampon
        uses: defrostediceman/crampon@v0.2.0
        with:
          config: image.toml
      - uses: actions/upload-artifact@v7
        with:
          name: image
          path: ${{ steps.crampon.outputs.output-dir }}
```

Pin the action to a release tag or commit. When it is referenced at a release
tag (including a release candidate such as `v0.2.0-rc.1`), it downloads that
Crampon release and checks it against the release's
`checksums.txt`; at any other ref (a branch or commit) it builds Crampon from
the action's own source.

## Inputs

| Input | Default | Meaning |
| --- | --- | --- |
| `config` | `image.toml` | Image configuration, relative to the workspace. |
| `version` | the action's tag | Crampon release, or `source` to build from the action's checkout. |
| `boot-test` | `true` | Boot the image and wait for the serial login prompt; an OCI image is instead loaded into Docker and run, and `boot-expect` is matched against `/etc/alpine-release` from it. |
| `boot-expect` | none | Extended regular expression that must also appear on the serial console, such as a first-boot script's output. |
| `boot-cidata` | none | Directory, relative to the workspace, with `user-data` and `meta-data` attached as a NoCloud seed (a FAT disk labelled `cidata`) during the boot test, for images with `cloud.init`. |
| `boot-timeout` | `300` | Seconds to wait for the boot test. |
| `token` | `github.token` | Token used to download the Crampon release. |

## Outputs

| Output | Meaning |
| --- | --- |
| `output-dir` | Directory holding the image, `manifest.json` and `SHA256SUMS`. |
| `image` | Path of the disk image. |
| `manifest` | Path of `manifest.json`. |

## Notes

- The image is built with `sudo`: Ubuntu restricts the unprivileged user
  namespaces that rootless builds need. The output is handed back to the
  runner user.
- KVM is used for the boot test when the runner exposes `/dev/kvm`
  (GitHub-hosted Linux runners do); otherwise QEMU falls back to emulation,
  which is slower.
- The action needs a runner with `sudo` without a password, such as
  `ubuntu-latest`, `ubuntu-24.04` or, for arm64, `ubuntu-24.04-arm`; `apt-get`
  is used only to install QEMU user-mode emulation for a cross-architecture
  build.
- An image is built natively when `image.arch` matches the runner. Otherwise
  the action installs QEMU user-mode emulation and builds through it, so an
  aarch64 image can be built on `ubuntu-latest`; it is faster on an arm64
  runner.
- While this repository is private, other repositories can use the action only
  if repository settings allow access from them, and the default `token` can
  download releases only in the same repository.
