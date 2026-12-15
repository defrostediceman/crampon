# Verifying releases

Release tags are annotated tags on `main`, made by the Tag workflow or, for a
pre-release, by hand.

Binaries and container images are signed with Sigstore, using the release
workflow's GitHub identity rather than a key, and have signed SLSA build
provenance. Use the tag of the release you are installing.

## Release binary

```sh
arch=amd64       # or arm64
version=v0.6.1   # the release you are installing
base="https://github.com/defrostediceman/crampon/releases/download/$version"
for f in "crampon-linux-$arch" checksums.txt; do
  curl -fsSLO "$base/$f"
  curl -fsSLO "$base/$f.sigstore.json"
done

identity="https://github.com/defrostediceman/crampon/.github/workflows/release-trusted.yaml@refs/heads/main"
repository=defrostediceman/crampon
for f in checksums.txt "crampon-linux-$arch"; do
  cosign verify-blob "$f" --bundle "$f.sigstore.json" \
    --certificate-identity "$identity" \
    --certificate-github-workflow-repository "$repository" \
    --certificate-github-workflow-ref "refs/tags/$version" \
    --certificate-oidc-issuer https://token.actions.githubusercontent.com
done
sha256sum --check --ignore-missing checksums.txt

gh attestation verify "crampon-linux-$arch" --repo "$repository" \
  --cert-identity "$identity" --source-ref "refs/tags/$version"
```

Crampon's releases are moving to a workflow shared with other repositories.
For a release whose binaries it signed, use this identity instead:

```sh
identity="https://github.com/defrostediceman/actions/.github/workflows/release.yaml@refs/heads/main"
```

It signs for every repository that calls it, so the checks above of the
repository and the tag matter as much as the identity. Container images keep
the first identity.

## Container image

```sh
version=v0.6.1
image=ghcr.io/defrostediceman/crampon:$version
identity="https://github.com/defrostediceman/crampon/.github/workflows/release-trusted.yaml@refs/heads/main"
cosign verify "$image" \
  --certificate-identity "$identity" \
  --certificate-github-workflow-repository defrostediceman/crampon \
  --certificate-github-workflow-ref "refs/tags/$version" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
gh attestation verify "oci://$image" --repo defrostediceman/crampon \
  --cert-identity "$identity" --source-ref "refs/tags/$version"
```
