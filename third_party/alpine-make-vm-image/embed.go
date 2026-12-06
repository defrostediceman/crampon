// Package upstream embeds Crampon's pinned image-building backend and trust
// material. The source and adapter patch remain beside this file for review.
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

const (
	Repository      = "https://github.com/alpinelinux/alpine-make-vm-image"
	Tag             = "v0.13.4"
	Commit          = "ab659ff532b0e27684a08d11df116b9f7665081a"
	OriginalSHA256  = "c643b7f894e34575836c4835bd2ded6f27958ea5212c1295b4f82ccd0b670029"
	EffectiveSHA256 = "7798cb5aeccbdb27786516b62ea8ebe9c089e0faf91040e09a7f074243129f05"
	PatchID         = "crampon-v1-30008f99a5f6"
	APKToolsVersion = "2.14.10"
	APKToolsURL     = "https://gitlab.alpinelinux.org/api/v4/projects/5/packages/generic/v2.14.10/x86_64/apk.static"
	APKToolsSHA256  = "34bb1a96f0258982377a289392d4ea9f3f4b767a4bb5806b1b87179b79ad8a1c"
)

//go:embed alpine-make-vm-image
var Script []byte

//go:embed LICENSE
var License []byte

//go:embed crampon.patch
var Patch []byte

var keyLine = regexp.MustCompile(`(?m)^([0-9a-f]{8}):([^\n]+)$`)

func Verify() error {
	sum := sha256.Sum256(Script)
	if hex.EncodeToString(sum[:]) != EffectiveSHA256 {
		return errors.New("embedded backend checksum mismatch")
	}
	return nil
}

func Materialize(dir string) (scriptPath, keysDir string, err error) {
	if err = Verify(); err != nil {
		return "", "", err
	}
	scriptPath = filepath.Join(dir, "alpine-make-vm-image")
	if err = os.WriteFile(scriptPath, Script, 0o700); err != nil {
		return "", "", err
	}
	keysDir = filepath.Join(dir, "keys")
	if err = os.Mkdir(keysDir, 0o700); err != nil {
		return "", "", err
	}
	matches := keyLine.FindAllStringSubmatch(extractKeyBlock(string(Script)), -1)
	if len(matches) == 0 {
		return "", "", errors.New("embedded backend contains no Alpine signing keys")
	}
	for _, m := range matches {
		body := strings.ReplaceAll(m[2], `\n`, "\n")
		pem := fmt.Sprintf("-----BEGIN PUBLIC KEY-----\n%s\n-----END PUBLIC KEY-----\n", body)
		name := "alpine-devel@lists.alpinelinux.org-" + m[1] + ".rsa.pub"
		if err = os.WriteFile(filepath.Join(keysDir, name), []byte(pem), 0o600); err != nil {
			return "", "", err
		}
	}
	return scriptPath, keysDir, nil
}

func TrustMaterialID() string {
	sum := sha256.Sum256([]byte(extractKeyBlock(string(Script))))
	return "backend-alpine-keys-sha256:" + hex.EncodeToString(sum[:])
}
func extractKeyBlock(script string) string {
	start := strings.Index(script, "readonly ALPINE_KEYS='")
	if start < 0 {
		return ""
	}
	rest := script[start+len("readonly ALPINE_KEYS='"):]
	end := strings.Index(rest, "\n'\n")
	if end < 0 {
		return ""
	}
	return rest[:end]
}
