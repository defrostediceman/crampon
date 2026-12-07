# GitHub Action

The repository is a GitHub Action: on an Ubuntu runner it builds an image from
your configuration and boot-tests it.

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

Pin it to a release tag or commit. At a release tag it downloads that release
and checks it against its `checksums.txt`; at any other ref it builds Crampon
from source.

## Inputs

| Input | Default | Meaning |
| --- | --- | --- |
| `config` | `image.toml` | Configuration, relative to the workspace. |
| `version` | the action's tag | Crampon release to use, or `source`. |
| `boot-test` | `true` | Boot the image with `crampon test`. An OCI image is loaded into Docker and its command run instead. |
| `boot-expect` | none | Must appear on the console, or in an OCI image's output. |
| `boot-cidata` | none | NoCloud seed directory for the boot test (see [boot testing](testing.md)). |
| `boot-timeout` | `300` | Seconds to wait. |
| `token` | `github.token` | Token for downloading the release. |

## Outputs

| Output | Meaning |
| --- | --- |
| `output-dir` | Directory with the image, `manifest.json` and `SHA256SUMS`. |
| `image` | Path of the image. |
| `manifest` | Path of `manifest.json`. |

## Notes

- It builds with `sudo`, as Ubuntu restricts the user namespaces rootless
  builds need, and hands the output back to the runner user.
- It needs passwordless `sudo`: `ubuntu-latest`, `ubuntu-24.04` or, for arm64,
  `ubuntu-24.04-arm`. The boot test uses KVM where the runner has it.
- An image for the other architecture is built through QEMU user-mode
  emulation, which the action installs; an arm64 runner is faster for
  aarch64.
- While this repository is private, other repositories can use the action only
  if its settings allow them, and `token` can download releases only here.
