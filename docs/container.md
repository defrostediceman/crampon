# Container image

Each release publishes a container image for amd64 and arm64:

```text
ghcr.io/defrostediceman/crampon:<version>   # for example v0.2.0
ghcr.io/defrostediceman/crampon:latest      # the latest final release
```

The image holds only Crampon and CA certificates: a build installs its image
tools from Alpine, so nothing else is needed. A release's image is pushed
only after it has built and booted an image on its architecture.

## Running a build

Mount the directory that holds the configuration at `/work` and pass the
configuration path relative to it. `image.output_dir` must also lie inside the
mounted directory.

With rootless Podman (recommended):

```sh
podman run --rm --privileged -v "$PWD:/work:z" ghcr.io/defrostediceman/crampon:v0.2.0 build image.toml
```

With Docker:

```sh
docker run --rm --privileged -v "$PWD:/work" ghcr.io/defrostediceman/crampon:v0.2.0 build image.toml
```

To keep downloaded packages between container builds, mount a volume at the
cache directory, for example `-v crampon-cache:/root/.cache/crampon`.

`validate` needs no extra privileges:

```sh
podman run --rm -v "$PWD:/work:z" ghcr.io/defrostediceman/crampon:v0.2.0 validate image.toml
```

## Why `--privileged`

A build mounts `/proc` and a private `/dev` inside its own mount and PID
namespaces. Container runtimes block that by default through seccomp,
masked `/proc` paths and, on SELinux hosts, the container's label.
No device or extra mapping is needed: Crampon never uses loop or NBD
devices.

Under rootless Podman, `--privileged` grants nothing beyond your own user
namespace: the build runs as your user on the host and the output belongs to
you. That makes rootless Podman the way to build without root on hosts that
restrict unprivileged user namespaces (such as Ubuntu). The narrower set of
options that also works with rootless Podman is:

```sh
podman run --rm --cap-add SYS_ADMIN --security-opt seccomp=unconfined \
  --security-opt unmask=ALL --security-opt label=disable \
  -v "$PWD:/work" ghcr.io/defrostediceman/crampon:v0.2.0 build image.toml
```

Under rootful Docker, `--privileged` is root on the host, as `sudo crampon`
would be. Crampon then hands the output to the owner of the directory it is
published into, normally the user who ran Docker.

## Other architectures

An image for the host's own architecture builds natively. A
cross-architecture build (`image.arch = "aarch64"` on an x86_64 host, or the
reverse) needs QEMU user-mode emulation registered on the **host**, as
described in [installation](installation.md#other-architectures); the
container uses the host kernel's handler.

On macOS and Windows, Docker Desktop and Podman Desktop run containers in a
Linux VM, where the image should work; this is not yet tested.

## Building the image locally

```sh
just build       # dist/crampon-linux-<arch>
just container   # crampon:dev, with Podman
```
