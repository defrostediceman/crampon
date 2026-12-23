# Verifying releases

Release tags are annotated tags on `main`, made by the Tag workflow or, for a
pre-release, by hand.

Binaries and container images are signed with Sigstore, using the release
workflow's GitHub identity rather than a key, and have signed SLSA build
provenance. Use the tag of the release you are installing.

## Release binary

The identity that signed a release's files depends on its version:

- v0.3.0 to v0.7.0: Crampon's own release workflow.
- Later releases: a release workflow shared with other repositories.

The shared workflow signs for every repository that calls it, so the checks
below of the repository and the tag matter as much as the identity.

```sh
arch=amd64       # or arm64
version=v0.7.1   # the release you are installing
repository=defrostediceman/crampon
if [ "$(printf '%s\n' v0.7.0 "$version" | sort -V | tail -n 1)" = v0.7.0 ]; then
  identity="https://github.com/defrostediceman/crampon/.github/workflows/release-trusted.yaml@refs/heads/main"
else
  identity="https://github.com/defrostediceman/actions/.github/workflows/release.yaml@refs/heads/main"
fi
base="https://github.com/$repository/releases/download/$version"
for f in checksums.txt "crampon-linux-$arch"; do
  curl -fsSLO "$base/$f"
  curl -fsSLO "$base/$f.sigstore.json"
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

An RPM or a sysext image is signed the same way: use its file name in place of
the binary's, and leave out `checksums.txt`.

## Container image

Every container image is signed by Crampon's own release workflow, whatever
its version.

```sh
version=v0.7.1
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
