# Development

The host needs `just` and Podman, not Go: `just go` runs the pinned toolchain
in `tools/Containerfile`, locally and in CI. Every CI step is a recipe:

```sh
just check                  # vendored reference, tests, vet and lint
just ci                     # what the PR checks run, but for `just sysext-merge-test`
just build                  # dist/crampon
just vm disk.qcow2          # interactive console; Ctrl-C stops the VM, which changes the disk
just vm disk.qcow2 x86_64 4G 4      # architecture, memory and CPUs
just install-test CONFIG "-e -L"    # install to a blank disk, here encrypted, and boot that
just flash-test             # crampon flash in a VM, on simulated drives
just iso-test               # boot a live ISO as a USB drive, with changes kept and without
just raspberry-pi-test      # boot an image on emulated Raspberry Pis, upgrade it and restart
just test -run Config -v    # arguments go to go test
just vuln                   # govulncheck
just container              # crampon:dev, with Podman
```

`install-test`, `iso-test` and `raspberry-pi-test` need their configuration built
first, from `tests/integration/`. For `physical-secure-boot.toml`, first run `just test-keys`.

Unit tests need no root. Image builds and boot tests run in the Integration
workflow through the repository's own action. `main` requires only its last job,
`all image tests`, which needs all the others: add a new job there too.

Pull requests are squashed, so a pull request's title becomes the commit on
`main`. CI checks that it is a conventional commit of at most 100 characters;
`just lint-title "TITLE"` does the same here.

`just act` runs the PR validation workflow
[on this machine](https://github.com/defrostediceman/actions#running-ci-locally-with-act).
The steps run as you, so run only branches you trust. Integration also builds
images with `sudo` and Docker.

The `justfile` holds what the recipes share, and imports one file per area from
`just/`.

- Dependencies are pinned, and
  [Renovate](https://github.com/defrostediceman/actions#renovate) updates them.
- Workflows use the shared
  [defrostediceman/actions](https://github.com/defrostediceman/actions) at `main`.
  `ACTIONS=<path>` makes the recipes use a local copy, to test a change to it.

## The weekly workflow

Every Monday, `weekly.yaml` tries what can break with no change here. It blocks
nothing, so read its failures:

- `alpine edge` builds and boots images of Alpine's next release. Fix what fails
  before that release comes out, as `latest-stable` then names it.
- `alpine latest-stable` does so with the release that `crampon new` chooses.
- `vuln` looks for known vulnerabilities in the Go code. Title an update that
  mends one `fix(deps): …`, as `chore` makes no release.
- `upstream-check` fails on a new alpine-make-vm-image.

GitHub stops the schedule after 60 days without a commit, and says so by email.

## The alpine-make-vm-image reference

The [weekly workflow](#the-weekly-workflow) fails when there is a new release.
Then:

```sh
just update-upstream            # latest release, or: just update-upstream v0.14.0
just verify-upstream-remote     # check the vendored copy and its pins upstream
just check
```

Read the diff before you commit it, above all the signing keys and the
`apk.static` pin. Each `TestFactsMatchUpstream` failure names a behaviour to port in
`internal/backend`.

## Releases

Every push to `main` may release. The Tag workflow runs the shared
`release-tag` action, which reads the conventional commits since the last
final release:

- `fix`, `perf` and `revert` (or GitHub's `Revert "…"`) make a patch;
- `feat` makes a minor;
- `!` makes a major, or a minor before 1.0;
- other types release nothing.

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

Release runs `release-trusted.yaml` from `main`. The shared
[release workflow](https://github.com/defrostediceman/actions#releases) builds and
signs the files, and leaves a draft. Crampon's jobs then try it:

- They install its RPM, and build and boot an image with its binary.
- They build the container image, from a binary whose signature they check first,
  and sign its provenance.
- The draft is published if it still holds exactly the files that were signed.

`just release-dry-run` builds the same files here and signs them with
throwaway keys.

A fully green final release becomes `latest` only if it is the highest final
release; a fully green pre-release is published as a pre-release.

### If a release is bad

Merge a `fix`: it is released by itself, and becomes `latest`. Until then, give
downloads and the container image the last good release:

```sh
gh release edit vX.Y.Z --latest
docker buildx imagetools create -t ghcr.io/defrostediceman/crampon:latest \
  ghcr.io/defrostediceman/crampon:vX.Y.Z
```

Leave the bad release up, as configurations and workflows may name it.

### RPM signing key

The release signs the RPMs with the OpenPGP key in the `RPM_SIGNING_KEY`
secret: an armoured OpenPGP v6 private key, hybrid post-quantum
ML-DSA-65+Ed25519, with no password. Its public half is
`packaging/RPM-GPG-KEY-defrostediceman`, shared by defrostediceman's
projects.

- `rpmbuild` builds the RPMs unsigned, with the shared `rpm-build` recipe of
  defrostediceman/actions. The shared release workflow then signs them with
  `rpmsign` and Sequoia's `sq`. Its public key is the same one as that file, which
  Crampon checks the draft's RPMs against.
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
