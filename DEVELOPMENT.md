# Development

The Go toolchain is pinned in `go.mod`. All release binaries use `CGO_ENABLED=0`,
`-trimpath`, and `-buildvcs=false`.

## Ordinary checks

```sh
just test
just vet
just lint
just check
```

These checks require neither root nor network access. Tests must use controlled
dependencies for build ordering and must not attach an NBD device.

## Privileged checks

`just image-build` needs root and the host utilities listed in the README.
`just boot-test` additionally needs QEMU and OVMF. Run these in a disposable
Linux builder/test VM: cancellation and failed-build tests intentionally exercise
mount and NBD cleanup.

Never report a mocked runner as an image or boot test. Preserve the unbooted
published image and boot a copy with fresh firmware variables.

## Updating upstream

The backend, license, Alpine signing keys, bootstrap APK tool and adapter patch
are independently pinned. An update must:

```sh
just deps-update-upstream v0.13.5
```

The updater resolves annotated tags to their peeled commit, downloads by that
immutable commit, reapplies the checked-in adapter patch, and refreshes source
and provenance hashes. It refuses the update if the patch no longer applies.
After that mechanical step, an update must:

1. verify the upstream commit and original SHA-256;
2. refresh the small adapter patch and effective SHA-256;
3. review every host command and environment input used by the script;
4. run all ordinary tests, the privileged build matrix and UEFI boot tests;
5. record tested tool, Alpine, kernel, GRUB and OVMF versions.
