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

Pull requests are squashed, so a pull request's title becomes the commit on
`main`. CI checks that it is a conventional commit of at most 100 characters;
`just lint-title "TITLE"` does the same here.

`just act` runs the PR validation workflow on this machine with
[act](https://github.com/nektos/act), and `just act list` names its jobs. The
steps run as you, so run only branches you trust.

The steps of PR validation that would change the machine are skipped. Those of
Integration are not: it builds images with `sudo` and Docker.

Every step of Crampon's workflows is a `just` recipe or an action. The
`justfile` holds what the recipes share, and imports one file per area from
`just/`: `dev`, `ci`, `release`, `rpm`, `sysext`, `container` and `deps`.

Dependencies, Actions, images and tools are pinned. Renovate proposes updates
weekly, with the settings shared in
[defrostediceman/actions](https://github.com/defrostediceman/actions#renovate).
Patch, minor and digest updates merge once the checks pass.

cosign is pinned by checksum too. Renovate moves its version, and `just ci`
fails until `just repin` on its branch writes the checksums the release
publishes.

The shared actions and recipes of
[defrostediceman/actions](https://github.com/defrostediceman/actions) are the
exception: workflows use them at `main`, so a change there reaches every
repository at once.

- `just sysext` builds the sysext images with the shared `sysext` recipe. It
  keeps a clone of that repository's `main` in the user's cache directory.
- Offline it uses that clone as it is, and says so. In CI it fails instead.
- `ACTIONS=<path>` uses a local copy instead, to test a change to it.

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

Every push to `main` may release. The Tag workflow runs the shared
`release-tag` action, which reads the conventional commits since the last
final release:

- `fix`, `perf` and `revert` (or GitHub's `Revert "…"`) make a patch;
- `feat` makes a minor;
- `!` makes a major, or a minor before 1.0;
- other types release nothing.

Merges are squashed, so the pull request title decides.

When a release is due, it makes an annotated tag on that commit and starts the
Release workflow on it. Re-running Tag starts Release again for a final tag on
that commit that is not published and has no run in progress.

A release that failed is finished by re-running its Release run's failed jobs,
within a week, or all of them.

For a pre-release, push an annotated tag on `main` by hand:

```sh
git tag -a vX.Y.Z-rc.N -m vX.Y.Z-rc.N
git push origin vX.Y.Z-rc.N
```

Release runs `release-trusted.yaml` from `main`, which uses the shared
[release workflow](https://github.com/defrostediceman/actions#releases):

- The shared workflow refuses a tag that is not annotated or not on `main`.
  It runs `just check`, builds the files with `just release-assets`, signs them
  and leaves a draft.
- The job that signs those files runs no code of Crampon's, and the jobs that
  build and check them hold no secret and cannot sign.
- Crampon's jobs try the draft: they install its RPM, and build and boot an
  image with its binary. They then build the container image, from a binary
  whose signature they check first, and sign it.
- The shared workflow publishes the draft, if it still holds exactly the files
  that were signed.

`just release-dry-run` builds the same files here and signs them with
throwaway keys.

A fully green final release becomes `latest` only if it is the highest final
release; a fully green pre-release is published as a pre-release.

### RPM signing key

The release signs the RPMs with the OpenPGP key in the `RPM_SIGNING_KEY`
secret: an armoured OpenPGP v6 private key, hybrid post-quantum
ML-DSA-65+Ed25519, with no password. Its public half is
`packaging/RPM-GPG-KEY-defrostediceman`, shared by defrostediceman's
projects.

- nfpm builds the RPMs unsigned. The shared release workflow then signs them
  with `rpmsign` and Sequoia's `sq`. Its public key is the same one as that
  file, which Crampon checks the draft's RPMs against.
- Fedora 45 is the supported floor. Fedora 44 and CentOS Stream 10 verified
  the signature too when tested.
- Set the key as a secret of the `release` environment, never as a
  repository secret, which every workflow could read.
- A release fails without the secret, or if its RPMs are not signed
  only with ML-DSA-65+Ed25519 signatures that verify against the file.
- `just rpm-sign-test` proves the signing path in CI with a key made for the
  test.
- To replace the key, change the secret, this file and the one in
  defrostediceman/actions together.

`SUMS_SIGNING_KEY`, beside it in the `release` environment, signs `SHA256SUMS`
as `SHA256SUMS.gpg` for systemd-sysupdate, which cannot read a post-quantum
key. Its public half is `SUMS-GPG-KEY-defrostediceman` in
defrostediceman/actions.

The RPM key was made with:

```sh
sq key generate --own-key --without-password \
  --profile rfc9580 --cipher-suite mldsa65-ed25519 \
  --can-sign --cannot-encrypt --cannot-authenticate \
  --name "defrostediceman package signing" --expiration 2y \
  --output private.pgp --rev-cert revocation.pgp
sq key delete --cert-file private.pgp --output RPM-GPG-KEY-defrostediceman
```

`--own-key` also keeps a copy in the local `sq` key store. Once the secret
is set and the files are backed up, delete that copy with
`sq key delete --cert <fingerprint>`.

The secret belongs to the `release` environment, which only `v*` tags may
use. Pull requests, Renovate and runs on `main` cannot read it. Anyone who
can push a `v*` tag still can, unlike the Sigstore identity, which only the
workflow on `main` obtains.
