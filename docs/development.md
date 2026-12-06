# Development

The Go toolchain is pinned in `go.mod`. Release binaries use `CGO_ENABLED=0`,
`-trimpath`, and `-buildvcs=false`. `just` runs project tasks:

```sh
just test          # unprivileged unit tests
just test-cov      # coverage report
just vet           # Go vet
just lint          # pinned golangci-lint
just check         # dependency integrity, tests, vet, and lint
just build-local   # static host binary in dist/
just ci            # CI contract
just security      # pinned govulncheck
just image-build   # image build (rootless where the host allows it)
just image-build-root # image build with sudo
just boot-test     # crampon test: UEFI boot test of the built image
just release       # release binary and checksums
```

Ordinary tests must not require root or perform image builds. Image builds and
boot tests run in the Integration workflow on Ubuntu (through the repository's
own action) and locally with `just image-build` and `just boot-test`. A mocked
runner does not count as an image or boot test. Keep the published base
unchanged and boot a copy.

## Dependency management

Go modules and tools are pinned in `go.mod`, GitHub Actions use commit
references, and OCI images use digest references. Dependabot proposes Go
module and GitHub Actions updates weekly; its patch and minor updates merge
automatically once the required checks pass.

The native backend follows the vendored `alpine-make-vm-image` script, which
also supplies the Alpine signing keys and the apk-tools bootstrap pin. The
Upstream sync workflow checks for a new upstream release every Monday and, if
there is one, opens a pull request updating the reference and dispatches the
checks on it. It enables auto-merge only when nothing needs a human:

- if upstream changed something the backend copies, `TestFactsMatchUpstream`
  fails and the title says the backend needs porting;
- if the Alpine signing keys or the apk-tools bootstrap pin changed, the title
  says the trust material changed, since apk.static runs on build hosts.

`TestFactsMatchUpstream` cannot see behaviour upstream adds, so the workflow's
job summary shows the full upstream script diff for review.

Verify all external pins with:

```sh
just deps-local-verify
just deps-verify
```

## Updating the backend reference

```sh
just deps-update-upstream          # latest release
just deps-update-upstream v0.14.0  # a specific release
go test ./third_party/... ./internal/backend/...
```

The updater resolves the tag to its exact commit, downloads the script and
licence, and refreshes `provenance.toml`, `embed.go` and `SHA256SUMS`. Each
failure of `TestFactsMatchUpstream` names an upstream behaviour that changed:
port it in `internal/backend` (`facts.go` holds the copied values), update
the expectation, then run an image build and boot test.

Auto-merge needs "Allow auto-merge" enabled for the repository and the checks
marked as required on `main`.

## Releases

Pushing a `vX.Y.Z` or `vX.Y.Z-rc.N` tag runs the release workflow: the full
checks, the release build, publication as a pre-release, and a smoke test that
installs the published binary through the repository's action, builds an
image and boots it. A final release (no `-rc` suffix) is then promoted to the
latest release; one whose smoke test fails stays a pre-release. Release
candidates are tagged on a branch before it merges; final releases from
`main`.
