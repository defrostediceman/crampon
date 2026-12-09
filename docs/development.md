# Development

The Go toolchain is pinned in `go.mod`; `just` runs the tasks (`just` lists
them):

```sh
just check     # vendored reference, tests, vet and lint
just ci        # everything the PR checks run
just build     # dist/crampon
just image     # build examples/minimal.toml (CONFIG=… or an argument for another)
just boot      # boot it with crampon test
just test -run Config -v   # arguments go to go test
just vuln      # govulncheck
just release   # dist/crampon-linux-{amd64,arm64} and checksums.txt
just container # crampon:dev, with Podman
```

Every CI step is one of these recipes. Unit tests need no root and build no
images. Image builds and boot tests run in the Integration workflow, through
the repository's own action, and locally with `just image` and `just boot`.

## Dependencies

Go modules and tools are pinned in `go.mod`, GitHub Actions by commit and the
base image by digest. Dependabot proposes updates weekly; patch and minor
ones merge themselves once the checks pass.

## The alpine-make-vm-image reference

The Upstream sync workflow checks for a new `alpine-make-vm-image` release
every Monday, opens a pull request updating the vendored script and runs the
checks on it. It merges itself only when nothing needs a human: the title says
so when `TestFactsMatchUpstream` fails (upstream changed something the backend
copies) or when the signing keys or the `apk.static` pin changed. The job
summary shows the full script diff, since the test cannot see new behaviour.

By hand:

```sh
just update-upstream            # latest release, or: just update-upstream v0.14.0
just verify-upstream-remote     # check the vendored copy and its pins upstream
```

The update resolves the tag to its commit and refreshes the script, licence,
`provenance.toml`, `embed.go` and `SHA256SUMS`. Each `TestFactsMatchUpstream`
failure names a behaviour to port in `internal/backend` (`facts.go` holds the
copied values); then build and boot an image.

Auto-merge needs "Allow auto-merge" and required checks on `main`, which the
repository has once it is public.

## Releases

A release is made from a signed annotated SemVer tag, without build metadata,
on a commit that is on `main`. The local GPG or SSH signing key must be
registered with GitHub so GitHub marks the tag verified:

```sh
git tag -s v0.1.0 -m v0.1.0
git push origin v0.1.0
```

Do not push the first release tag while the repository is private: GitHub
artifact attestations on the Free plan are available only to public
repositories. See GitHub's [artifact attestation documentation][attestations].

Pushing a `vX.Y.Z` or `vX.Y.Z-rc.N` tag runs the release workflow. It rejects
unsigned, lightweight, non-SemVer, moved, or off-`main` tags before publishing.
The workflow runs the checks; builds Linux binaries for amd64 and arm64; adds
keyless Sigstore signatures and SLSA provenance; and smoke-tests the published
binaries through the action. It also builds, boots, signs and attests a
multi-architecture container image. The binaries, checksum file, Cosign
bundles, and provenance bundle are GitHub release assets.

A final release becomes `latest`; a failed smoke test leaves it a prerelease.
Release candidates are tagged before merging, final releases on `main`.
Artifact and provenance signing use short-lived workflow OIDC identities, so
no long-lived release-signing secret is stored in the repository. Sigstore
bundles contain the signature, certificate, and transparency-log proof; see
the [Sigstore blob-signing documentation][sigstore-blobs].

[attestations]: https://docs.github.com/en/actions/how-tos/secure-your-work/use-artifact-attestations/use-artifact-attestations
[sigstore-blobs]: https://docs.sigstore.dev/cosign/signing/signing_with_blobs/
