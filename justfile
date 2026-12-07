set shell := ["bash", "-euo", "pipefail", "-c"]

version := `git describe --tags --always --dirty 2>/dev/null || echo dev`
ldflags := "-s -w -X main.version=" + version
golangci := "GOTOOLCHAIN=go1.26.8 go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.13.0"
config := env("CONFIG", "examples/minimal.toml")
arch := if arch() == "aarch64" { "arm64" } else { "amd64" }

# List the recipes
default:
    @just --list --unsorted

# Build crampon for this host into dist/crampon
build:
    CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags "{{ ldflags }}" -o dist/crampon ./cmd/crampon

# Everything CI checks: the vendored reference, tests, vet and lint
check: verify-upstream test
    go vet ./...
    {{ golangci }} run ./...

# Unit tests; extra arguments go to go test (just test -run Config -v)
test *args:
    go test {{ args }} ./...

# Format the code
fmt:
    {{ golangci }} fmt ./...

# Scan for known vulnerabilities
vuln:
    go tool govulncheck ./...

# Build an image from a configuration (rootless where the host allows it)
image config=config: build
    dist/crampon build {{ config }}

# Boot the image a configuration built
boot config=config: build
    dist/crampon test {{ config }}

# Release binaries for amd64 and arm64, with checksums
release:
    for a in amd64 arm64; do CGO_ENABLED=0 GOOS=linux GOARCH=$a go build -trimpath -buildvcs=false -ldflags "{{ ldflags }}" -o dist/crampon-linux-$a ./cmd/crampon; done
    cd dist && sha256sum crampon-linux-* > checksums.txt

# Container image crampon:dev for this host, with Podman
container: release
    podman build --build-arg TARGETARCH={{ arch }} -t crampon:dev .

# Check the vendored alpine-make-vm-image against its recorded hashes
verify-upstream:
    cd third_party/alpine-make-vm-image && sha256sum --check --quiet SHA256SUMS

# Check the vendored reference and its pins against upstream (network)
verify-upstream-remote:
    scripts/deps-verify.sh

# Update the vendored alpine-make-vm-image (latest release, or a tag)
update-upstream tag="latest":
    scripts/deps-update-backend.sh {{ tag }}

# Remove build output
clean:
    rm -rf dist
