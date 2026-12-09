# Verifying releases

Crampon releases are signed without a long-lived key. GitHub Actions obtains a
short-lived certificate from Sigstore using OpenID Connect; the certificate
binds each signature to this repository's release workflow and the signature is
recorded in Sigstore's transparency log.

Release tags themselves are signed annotated Git tags. The maintainer's GPG or
SSH signing key must be registered with GitHub, and the release workflow accepts
only tags GitHub marks verified on a commit in `main`. Artifact attestations on
GitHub Free require the repository to be public, so the first release tag must
not be pushed before publication.

Release binaries also have signed SLSA build provenance. Container images have
a Cosign signature and registry-hosted provenance for each architecture and the
published multi-architecture image.

## Release binary

Download the binary, checksums and their Sigstore bundles from the release:

```sh
arch=amd64   # or arm64
version=v0.2.0
base="https://github.com/defrostediceman/crampon/releases/download/$version"
curl -LO "$base/crampon-linux-$arch"
curl -LO "$base/crampon-linux-$arch.sigstore.json"
curl -LO "$base/checksums.txt"
curl -LO "$base/checksums.txt.sigstore.json"
```

With Cosign 3, verify that the release workflow signed the checksum file and
binary, then check the binary's digest:

```sh
identity="https://github.com/defrostediceman/crampon/.github/workflows/release.yaml@refs/tags/$version"
issuer=https://token.actions.githubusercontent.com

cosign verify-blob checksums.txt \
  --bundle checksums.txt.sigstore.json \
  --certificate-identity "$identity" \
  --certificate-oidc-issuer "$issuer"
cosign verify-blob "crampon-linux-$arch" \
  --bundle "crampon-linux-$arch.sigstore.json" \
  --certificate-identity "$identity" \
  --certificate-oidc-issuer "$issuer"
sha256sum --check --ignore-missing checksums.txt
```

The independently stored provenance can be checked with GitHub CLI:

```sh
gh attestation verify "crampon-linux-$arch" \
  --repo defrostediceman/crampon \
  --signer-workflow defrostediceman/crampon/.github/workflows/release.yaml \
  --source-ref "refs/tags/$version"
```

## Container image

Verify the image signature with Cosign:

```sh
image=ghcr.io/defrostediceman/crampon:v0.2.0
version=${image##*:}
identity="https://github.com/defrostediceman/crampon/.github/workflows/release.yaml@refs/tags/$version"

cosign verify "$image" \
  --certificate-identity "$identity" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

Verify its signed build provenance with GitHub CLI:

```sh
gh attestation verify "oci://$image" \
  --repo defrostediceman/crampon \
  --signer-workflow defrostediceman/crampon/.github/workflows/release.yaml \
  --source-ref "refs/tags/$version"
```

Verification must use a tag or digest from the release being installed. A valid
signature proves which workflow signed the exact bytes; provenance additionally
records the repository, commit and workflow that built them.
