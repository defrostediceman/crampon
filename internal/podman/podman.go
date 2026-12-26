// Package podman downloads the container images an image is to start with.
package podman

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"

	"github.com/docker/cli/cli/config"
	"github.com/docker/cli/cli/config/types"
	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/layout"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

// podmanLogins finds the logins of podman login, which authn.DefaultKeychain
// leaves out when Docker has a configuration, and for root.
type podmanLogins struct{}

func (podmanLogins) Resolve(target authn.Resource) (authn.Authenticator, error) {
	path := os.Getenv("REGISTRY_AUTH_FILE")
	if dir := os.Getenv("XDG_RUNTIME_DIR"); path == "" && dir != "" {
		path = dir + "/containers/auth.json"
	} else if path == "" {
		path = fmt.Sprintf("/run/containers/%d/auth.json", os.Getuid())
	}
	f, err := os.Open(path)
	if err != nil {
		return authn.Anonymous, nil
	}
	defer f.Close()
	logins, err := config.LoadFromReader(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	registry := target.RegistryStr()
	if registry == name.DefaultRegistry {
		registry = "docker.io"
	}
	for _, key := range []string{target.String(), registry} {
		login, err := logins.GetAuthConfig(key)
		if err != nil {
			return nil, err
		}
		login.ServerAddress = ""
		if login != (types.AuthConfig{}) {
			return authn.FromConfig(authn.AuthConfig{Username: login.Username, Password: login.Password, Auth: login.Auth, IdentityToken: login.IdentityToken, RegistryToken: login.RegistryToken}), nil
		}
	}
	return authn.Anonymous, nil
}

var architectures = map[string]string{"x86_64": "amd64", "aarch64": "arm64"}

// Fetch downloads the images for arch into an OCI layout in dir, where they
// share layers, and returns the digest of each. It logs in to registries as
// podman and docker do on this machine.
func Fetch(ctx context.Context, dir, arch string, images []string) ([]string, error) {
	path, err := layout.Write(dir, empty.Index)
	if err != nil {
		return nil, err
	}
	digests := make([]string, len(images))
	for i, image := range images {
		digest, err := fetch(ctx, path, architectures[arch], image)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", image, err)
		}
		digests[i] = digest.Hex
	}
	return digests, nil
}

func fetch(ctx context.Context, path layout.Path, arch, image string) (v1.Hash, error) {
	ref, err := name.ParseReference(image, name.StrictValidation)
	if err != nil {
		return v1.Hash{}, err
	}
	desc, err := remote.Get(ref, remote.WithContext(ctx), remote.WithAuthFromKeychain(authn.NewMultiKeychain(podmanLogins{}, authn.DefaultKeychain)),
		remote.WithPlatform(v1.Platform{OS: "linux", Architecture: arch}))
	if err != nil {
		return v1.Hash{}, err
	}
	img, err := desc.Image()
	if err != nil {
		return v1.Hash{}, err
	}
	config, err := img.ConfigFile()
	if err != nil {
		return v1.Hash{}, err
	}
	if config.Architecture != arch {
		return v1.Hash{}, fmt.Errorf("the image is for %s, not %s", config.Architecture, arch)
	}
	if err := path.WriteImage(img); err != nil {
		return v1.Hash{}, err
	}
	// Keep the index of a multi-platform image, though not its other images:
	// podman looks up an image pinned by the digest of its index.
	if desc.MediaType.IsIndex() {
		if err := path.WriteBlob(desc.Digest, io.NopCloser(bytes.NewReader(desc.Manifest))); err != nil {
			return v1.Hash{}, err
		}
	}
	return desc.Digest, path.AppendDescriptor(v1.Descriptor{
		MediaType: desc.MediaType, Size: desc.Size, Digest: desc.Digest,
		Annotations: map[string]string{"org.opencontainers.image.ref.name": image},
	})
}
