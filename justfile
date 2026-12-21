set shell := ["bash", "-euo", "pipefail", "-c"]
set ignore-comments

root := justfile_directory()
_pin := 'v=$(sed -nE "s/^FROM[[:space:]]+([^[:space:]]+)[[:space:]]+AS[[:space:]]+$2[[:space:]]*\r?$/\1/Ip" "$1"); [ -n "$v" ] && [ "$(printf "%s\n" "$v" | wc -l)" -eq 1 ] || { echo "$1: need exactly one FROM ... AS $2" >&2; exit 1; }; printf %s "$v"'
go_image := shell(_pin, root / "tools/Containerfile", "go")
fedora_image := shell(_pin, root / "tools/Containerfile", "fedora")
version := `git describe --tags --always --dirty 2>/dev/null || echo dev`
arch := if arch() == "aarch64" { "arm64" } else { "amd64" }
runtime := env("CONTAINER_RUNTIME", "podman")
repo := env("GITHUB_REPOSITORY", "defrostediceman/crampon")

import 'just/dev.just'
import 'just/ci.just'
import 'just/release.just'
import 'just/rpm.just'
import 'just/sysext.just'
import 'just/container.just'
import 'just/deps.just'

[private]
default:
    @just --list --unsorted

# The shared recipes of defrostediceman/actions: ACTIONS, if set, or a clone of
# its main, kept in the cache and brought up to date. Prints its path. Offline
# it is used as it is, but never in CI, where a release would be built by old
# recipes.
[private]
_actions:
    #!/usr/bin/env bash
    set -euo pipefail
    if [[ -n ${ACTIONS:-} ]]; then realpath -e -- "$ACTIONS"; exit 0; fi
    d=${XDG_CACHE_HOME:-$HOME/.cache}/defrostediceman-actions/repo
    mkdir -p "${d%/*}"
    exec 9> "$d.lock"
    flock 9
    if [[ ! -f $d/just/shared.just ]] || ! git --git-dir="$d/.git" rev-parse -q --verify HEAD >/dev/null 2>&1; then
        rm -rf "$d.new"
        git clone -q -b feat/ext-builder https://github.com/defrostediceman/actions "$d.new"
        rm -rf "$d"
        mv "$d.new" "$d"
    elif git -C "$d" fetch -q origin feat/ext-builder; then
        git -C "$d" checkout -q --force --detach FETCH_HEAD
        git -C "$d" clean -qfdx
    elif [[ ${CI:-} == true ]]; then
        echo "could not fetch defrostediceman/actions" >&2; exit 1
    else
        echo "offline: using the cached defrostediceman/actions at $(git -C "$d" rev-parse --short HEAD)" >&2
    fi
    printf '%s\n' "$d"
