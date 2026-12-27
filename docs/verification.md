# Verifying releases

Release files are signed with Sigstore, using a GitHub workflow's identity
rather than a key. They and the container images have SLSA build provenance,
signed the same way.

## Release files

This checks the binary, an RPM or a sysext image. It needs
[`gh`](https://cli.github.com), logged in:

```sh
version=vX.Y.Z             # the release you are installing
file=crampon-linux-amd64   # as the release names it
identity=https://github.com/defrostediceman/actions/.github/workflows/release.yaml@refs/heads/main
url=https://github.com/defrostediceman/crampon/releases/download/$version/$file
curl -fsSLO "$url"
gh attestation verify "$file" --repo defrostediceman/crampon \
  --cert-identity "$identity" --source-ref "refs/tags/$version"
```

Without a GitHub account, use `cosign`:

```sh
curl -fsSLO "$url.sigstore.json"
cosign verify-blob "$file" --bundle "$file.sigstore.json" \
  --certificate-identity "$identity" \
  --certificate-github-workflow-repository defrostediceman/crampon \
  --certificate-github-workflow-ref "refs/tags/$version" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

That workflow signs for every repository that calls it, so the checks of the
repository and the tag matter as much as the identity.

## Container image

The provenance of a container image is signed by Crampon's own release
workflow. With `gh`:

```sh
version=vX.Y.Z
image=ghcr.io/defrostediceman/crampon:$version
identity=https://github.com/defrostediceman/crampon/.github/workflows/release-trusted.yaml@refs/heads/main
gh attestation verify "oci://$image" --repo defrostediceman/crampon \
  --cert-identity "$identity" --source-ref "refs/tags/$version"
```

Or with `cosign`:

```sh
cosign verify-attestation "$image" --type slsaprovenance1 \
  --certificate-identity "$identity" \
  --certificate-github-workflow-repository defrostediceman/crampon \
  --certificate-github-workflow-ref "refs/tags/$version" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com > /dev/null
```
