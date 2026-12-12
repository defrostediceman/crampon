# Development

The host needs `just` and Podman, not Go: `just go` runs the pinned toolchain
in `tools/Containerfile`, locally and in CI. Every CI step is a recipe:

```sh
just check                  # vendored reference, tests, vet and lint
just ci                     # everything the PR checks run
just build                  # dist/crampon
just image                  # build examples/minimal.toml
just image examples/desktop.toml aarch64
just boot                   # build it if needed, then run crampon test
just vm disk.qcow2          # interactive console; Ctrl-C stops the VM
just test -run Config -v    # arguments go to go test
just vuln                   # govulncheck
just container              # crampon:dev, with Podman
```

Unit tests need no root. Image builds and boot tests run in the Integration
workflow through the repository's own action.

Dependencies, Actions and the base image are pinned. Dependabot proposes
updates weekly; patch and minor ones merge once the checks pass.

## The alpine-make-vm-image reference

The Upstream sync workflow checks for a new release every Monday and opens a
pull request. It merges itself unless `TestFactsMatchUpstream` fails or the
signing keys or `apk.static` pin changed. By hand:

```sh
just update-upstream            # latest release, or: just update-upstream v0.14.0
just verify-upstream-remote     # check the vendored copy and its pins upstream
```

Each `TestFactsMatchUpstream` failure names a behaviour to port in
`internal/backend`.

## Releases

Push a signed annotated SemVer tag on `main`. The signing key must be
registered with GitHub so the tag is marked verified:

```sh
git tag -s vX.Y.Z -m vX.Y.Z
git push origin vX.Y.Z
```

The tag workflow delegates to the trusted reusable workflow on protected
`main`; code supplied only by the tag cannot obtain Crampon's trusted signing
identity. The workflow rejects any unsigned tag or tag outside `main`. It keeps
the release as a draft while it builds, signs, attests and smoke-tests the
binaries, RPMs and container image. Only a fully green final release becomes
`latest`; a fully green pre-release is then published as a pre-release.
