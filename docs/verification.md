# Verifying releases

Release tags are signed by a maintainer key registered with GitHub, and the
release workflow accepts only tags GitHub marks verified. Release artifacts are
signed keylessly: the workflow gets a short-lived Sigstore certificate through
GitHub's OIDC, and each signature is in Sigstore's transparency log. Binaries
and container images also have signed SLSA build provenance. Use the tag of the
release you are installing.

## Release binary

```sh
arch=amd64       # or arm64
version=v0.2.0   # the release you are installing
base="https://github.com/defrostediceman/crampon/releases/download/$version"
for f in "crampon-linux-$arch" checksums.txt; do
  curl -fsSLO "$base/$f"
  curl -fsSLO "$base/$f.sigstore.json"
done

identity="https://github.com/defrostediceman/crampon/.github/workflows/release.yaml@refs/tags/$version"
for f in checksums.txt "crampon-linux-$arch"; do
  cosign verify-blob "$f" --bundle "$f.sigstore.json" \
    --certificate-identity "$identity" \
    --certificate-oidc-issuer https://token.actions.githubusercontent.com
done
sha256sum --check --ignore-missing checksums.txt

gh attestation verify "crampon-linux-$arch" --repo defrostediceman/crampon \
  --signer-workflow defrostediceman/crampon/.github/workflows/release.yaml \
  --source-ref "refs/tags/$version"
```

## Container image

```sh
version=v0.2.0
image=ghcr.io/defrostediceman/crampon:$version
cosign verify "$image" \
  --certificate-identity "https://github.com/defrostediceman/crampon/.github/workflows/release.yaml@refs/tags/$version" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
gh attestation verify "oci://$image" --repo defrostediceman/crampon \
  --signer-workflow defrostediceman/crampon/.github/workflows/release.yaml \
  --source-ref "refs/tags/$version"
```
