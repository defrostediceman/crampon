// Package upstream embeds the unmodified alpine-make-vm-image script that
// Crampon's native backend (internal/backend) follows. The script is not run:
// it is the reference for the backend's behaviour and the source of the Alpine
// signing keys and the pinned apk-tools bootstrap, so updating the vendored
// script also updates those pins.
package upstream

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Provenance of the vendored script; scripts/deps-update-backend.sh keeps
// these in step with provenance.toml.
const (
	Repository = "https://github.com/alpinelinux/alpine-make-vm-image"
	Tag        = "v0.13.4"
	Commit     = "ab659ff532b0e27684a08d11df116b9f7665081a"
	SHA256     = "c643b7f894e34575836c4835bd2ded6f27958ea5212c1295b4f82ccd0b670029"
)

//go:embed alpine-make-vm-image
var Script []byte

//go:embed LICENSE
var License []byte

var (
	keyLine = regexp.MustCompile(`(?m)^([0-9a-f]{8}):([^\n]+)$`)
	// The bootstrap must come from Alpine's own GitLab; a pin pointing
	// anywhere else fails here rather than being followed.
	apkURI     = regexp.MustCompile(`(?m)^: \$\{APK_TOOLS_URI:="(https://gitlab\.alpinelinux\.org/[^"]+/v([0-9.]+)/\$HOST_ARCH/apk\.static)"\}$`)
	apkSHA256  = regexp.MustCompile(`(?m)^\s*([a-z0-9_]+)\) : \$\{APK_TOOLS_SHA256:="([0-9a-f]{64})"\};;$`)
	keysPrefix = "readonly ALPINE_KEYS='"
)

// Verify checks that the embedded script is the recorded upstream revision.
func Verify() error {
	sum := sha256.Sum256(Script)
	if hex.EncodeToString(sum[:]) != SHA256 {
		return errors.New("embedded alpine-make-vm-image checksum mismatch")
	}
	return nil
}

// APKTools is the static apk-tools bootstrap that upstream pins.
type APKTools struct {
	Version, URL, SHA256 string
}

// APKToolsFor returns upstream's apk.static pin for hosts of the given Alpine
// architecture (x86_64 or aarch64).
func APKToolsFor(arch string) (APKTools, error) {
	uri := apkURI.FindSubmatch(Script)
	if uri == nil {
		return APKTools{}, errors.New("alpine-make-vm-image: apk-tools pin not found")
	}
	for _, m := range apkSHA256.FindAllSubmatch(Script, -1) {
		if string(m[1]) == arch {
			return APKTools{
				Version: string(uri[2]),
				URL:     strings.Replace(string(uri[1]), "$HOST_ARCH", arch, 1),
				SHA256:  string(m[2]),
			}, nil
		}
	}
	return APKTools{}, fmt.Errorf("alpine-make-vm-image pins no apk-tools for %s hosts", arch)
}

// WriteKeys writes the Alpine signing keys embedded in upstream into dir.
func WriteKeys(dir string) error {
	if err := Verify(); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	matches := keyLine.FindAllStringSubmatch(extractKeyBlock(string(Script)), -1)
	if len(matches) == 0 {
		return errors.New("alpine-make-vm-image contains no Alpine signing keys")
	}
	for _, m := range matches {
		body := strings.ReplaceAll(m[2], `\n`, "\n")
		pem := fmt.Sprintf("-----BEGIN PUBLIC KEY-----\n%s\n-----END PUBLIC KEY-----\n", body)
		name := "alpine-devel@lists.alpinelinux.org-" + m[1] + ".rsa.pub"
		if err := os.WriteFile(filepath.Join(dir, name), []byte(pem), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// TrustMaterialID identifies the set of signing keys.
func TrustMaterialID() string {
	sum := sha256.Sum256([]byte(extractKeyBlock(string(Script))))
	return "backend-alpine-keys-sha256:" + hex.EncodeToString(sum[:])
}

func extractKeyBlock(script string) string {
	start := strings.Index(script, keysPrefix)
	if start < 0 {
		return ""
	}
	rest := script[start+len(keysPrefix):]
	end := strings.Index(rest, "\n'\n")
	if end < 0 {
		return ""
	}
	return rest[:end]
}
