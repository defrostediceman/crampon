# Development

The host needs `just` and Podman, not Go. Every Go command runs through
`just go` in the digest-pinned image from `tools/Containerfile`, with an
isolated `crampon-go` cache volume. Local development and CI therefore use the
same Linux toolchain. Every CI step is a recipe:

```sh
just check     # vendored reference, tests, vet and lint
just ci        # everything the PR checks run
just build     # dist/crampon
just image     # build examples/minimal.toml for the host architecture
just image examples/desktop.toml aarch64 # configuration and architecture are optional
just boot      # build it, then boot it with crampon test
just vm dist/alpine-desktop/disk.qcow2 # interactive serial console; Ctrl-C exits
just test -run Config -v   # arguments go to go test
just vuln      # govulncheck
just container # crampon:dev, with Podman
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
git tag -s v0.1.0 -m v0.1.0
git push origin v0.1.0
```

The release workflow rejects unsigned, unverified, lightweight, moved and
off-`main` tags. It runs the checks, builds the binaries and container image,
signs them with Sigstore through the workflow's OIDC identity, attests their
provenance and smoke-tests the published release. A final release becomes
`latest`.
