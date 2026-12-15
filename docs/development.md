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

Every push to `main` may release. The Tag workflow runs `just release-next`,
which reads the conventional commits since the last final release:
`fix`, `perf` and `revert` (or GitHub's `Revert "…"`) make a patch, `feat` a
minor, and `!` or `BREAKING CHANGE` a major, which is a minor before 1.0.
Other types release nothing. Merges are squashed, so the pull request title
decides, along with a `BREAKING CHANGE:` line in its description.

When a release is due, `just release-main` makes an annotated tag on that
commit and starts the Release workflow on it. Re-running Tag starts Release
again for a final tag on that commit with no release, not even a draft, and no
run in progress. A release that failed and left a draft is finished by
re-running its Release run's failed jobs.

For a pre-release, push an annotated tag on `main` by hand:

```sh
git tag -a vX.Y.Z-rc.N -m vX.Y.Z-rc.N
git push origin vX.Y.Z-rc.N
```

Release delegates to the trusted reusable workflow on protected `main`; code
supplied only by the tag cannot obtain Crampon's trusted signing identity. It
rejects a tag that is not annotated, does not name a commit or is outside
`main`. It keeps the release as a draft while it builds, signs, attests and
smoke-tests the binaries, RPMs and container image. A fully green final
release becomes `latest` only if it is the highest final release; a fully
green pre-release is published as a pre-release.

### RPM signing key

The release signs the RPMs with the OpenPGP key in the `RPM_SIGNING_KEY`
secret: an armoured private key with no passphrase. Its public half is
`packaging/RPM-GPG-KEY-crampon`.

Once that file is in the repository, a release without the secret fails, and
`just rpm-check` verifies each signed RPM against it. To replace the key, change
the secret and the file together.
