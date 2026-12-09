# Running in a container

Each release publishes Crampon as a container image, for amd64 and arm64:

```text
ghcr.io/defrostediceman/crampon:<version>   # for example v0.2.0
ghcr.io/defrostediceman/crampon:latest      # the latest final release
```

It holds only Crampon and CA certificates, and is pushed only after it has
built and booted an image on its architecture. (To build container images
*with* Crampon, see [`format = "oci"`](configuration.md#container-images).)
Each published image is signed with Sigstore and has signed SLSA build
provenance; see [Verifying releases](verification.md#container-image).

## Running a build

The commands use `latest`; use a release tag instead to pin one, or to run a
pre-release.

Mount the directory that holds the configuration at `/work` and pass the
configuration path relative to it. `image.output_dir` must also lie inside the
mounted directory.

With rootless Podman (recommended):

```sh
podman run --rm --privileged -v "$PWD:/work:z" ghcr.io/defrostediceman/crampon:latest build image.toml
```

With Docker:

```sh
docker run --rm --privileged -v "$PWD:/work" ghcr.io/defrostediceman/crampon:latest build image.toml
```

To keep downloaded packages between container builds, mount a volume at the
cache directory, for example `-v crampon-cache:/root/.cache/crampon`.

`validate` needs no extra privileges:

```sh
podman run --rm -v "$PWD:/work:z" ghcr.io/defrostediceman/crampon:latest validate image.toml
```

## Why `--privileged`

A build mounts `/proc` and a private `/dev` in its own namespaces, which
runtimes block by default (seccomp, masked `/proc` paths, SELinux labels). No
devices are needed: Crampon uses no loop or NBD devices.

Under rootless Podman, `--privileged` grants nothing beyond your own user
namespace: the build runs as you and the output is yours. That makes it the
way to build without root where the host restricts user namespaces, as Ubuntu
does. These narrower options also work with rootless Podman:

```sh
podman run --rm --cap-add SYS_ADMIN --security-opt seccomp=unconfined \
  --security-opt unmask=ALL --security-opt label=disable \
  -v "$PWD:/work" ghcr.io/defrostediceman/crampon:latest build image.toml
```

Under rootful Docker, `--privileged` is root on the host, as `sudo crampon`
would be. Crampon then hands the output to the owner of the directory it is
published into, normally the user who ran Docker.

## Other architectures

A cross-architecture build needs QEMU user-mode emulation registered on the
host (see [installation](installation.md#other-architectures)); the container
uses the host kernel's.

On macOS and Windows, Docker Desktop and Podman Desktop run containers in a
Linux VM, where the image should work; this is not tested yet.

`just container` builds `crampon:dev` locally.
