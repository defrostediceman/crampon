# Running in a container

Each release publishes Crampon as a signed container image for amd64 and
arm64, holding only Crampon and CA certificates:

```text
ghcr.io/defrostediceman/crampon:<version>   # for example v0.2.0
ghcr.io/defrostediceman/crampon:latest      # the latest final release
```

See [verifying releases](verification.md#container-image). To build container
images *with* Crampon, see [`format = "oci"`](configuration.md#container-images).

## Running a build

Mount the configuration's directory at `/work`, with `image.output_dir` inside
it. Use a release tag instead of `latest` to pin one or run a pre-release.

```sh
podman run --rm --privileged -v "$PWD:/work:z" ghcr.io/defrostediceman/crampon:latest build image.toml
docker run --rm --privileged -v "$PWD:/work" ghcr.io/defrostediceman/crampon:latest build image.toml
```

Mount a volume at `/root/.cache/crampon` to keep downloaded packages.
`validate` needs no `--privileged`.

## Why `--privileged`

A build mounts `/proc` and a private `/dev` in its own namespaces, which
runtimes block by default. No devices are used.

Under rootless Podman, `--privileged` grants nothing beyond your own user
namespace, so it is the way to build without root where the host restricts
user namespaces, as Ubuntu does. Narrower options also work:

```sh
podman run --rm --cap-add SYS_ADMIN --security-opt seccomp=unconfined \
  --security-opt unmask=ALL --security-opt label=disable \
  -v "$PWD:/work" ghcr.io/defrostediceman/crampon:latest build image.toml
```

Under rootful Docker, `--privileged` is root on the host. The output goes to
the owner of the directory it is published into.

## Other architectures

Cross-architecture builds need QEMU user-mode emulation registered on the host
(see [installation](installation.md#other-architectures)). Docker Desktop and
Podman Desktop on macOS and Windows should work but are not tested.
