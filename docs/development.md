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
just image-build   # privileged image build
just boot-test     # fresh-OVMF UEFI boot test
just release       # release binary and checksums
```

Ordinary tests must not require root, attach NBD devices, or perform image
builds. Privileged build, cancellation, and boot checks belong in disposable
Linux builders. A mocked runner does not count as an image or boot test. Keep
the published base unchanged and boot a copy.

## Dependency management

Go modules and tools are pinned in `go.mod`. OCI images use digest references,
GitHub Actions use commit references, and Renovate tracks updates. The embedded
backend records its tag, exact commit, original and patched hashes, patch ID,
APK bootstrap checksum, and signing-key identifier.

Verify all external pins with:

```sh
just deps-local-verify
just deps-verify
```

## Updating the backend

```sh
just deps-update-upstream v0.13.5
```

The updater finds the exact commit to which an annotated tag points, downloads
that commit, reapplies the checked-in patch, and refreshes the source records
and hashes. It refuses the update if the patch no longer applies.

After the updater finishes:

1. verify the upstream commit and original SHA-256;
2. review or refresh the narrow adapter patch and effective SHA-256;
3. review every host command and environment input used by the backend;
4. run ordinary tests, the privileged image matrix, and UEFI boot tests;
5. record the tested host tools, Alpine branch, kernel, GRUB, and OVMF versions.
