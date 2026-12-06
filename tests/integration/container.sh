#!/usr/bin/env bash
# Builds an image with Crampon's container image and checks that the output
# belongs to the invoking user. Usage: container.sh IMAGE CONFIG
# The runtime is $CONTAINER_RUNTIME (default docker); run it rootful or as
# rootless Podman. Prints the output directory on success.
set -euo pipefail

image=$1
config=$2
runtime=${CONTAINER_RUNTIME:-docker}

output_dir=$("$runtime" run --rm -v "$PWD:/work" "$image" validate --json "$config" | jq -r .effective.output_dir)
host_output=$PWD/${output_dir#/work/}
# The build runs in its own namespaces, which needs --privileged; under
# rootless Podman that privilege stays inside the user's own namespace.
"$runtime" run --rm --privileged -v "$PWD:/work" "$image" build "$config" >&2
owner=$(stat -c %u:%g "$host_output" "$host_output"/* | sort -u)
if [[ "$owner" != "$(id -u):$(id -g)" ]]; then
    echo "container test: output is owned by $owner, not the invoking user" >&2
    exit 1
fi
echo "$host_output"
