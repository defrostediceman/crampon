package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestUpdateBinary(t *testing.T) {
	dir := t.TempDir()
	executable := filepath.Join(dir, "crampon")
	if err := os.WriteFile(executable, []byte("old"), 0o751); err != nil {
		t.Fatal(err)
	}
	attested := false
	o := updateOptions{
		Executable: executable,
		Arch:       "amd64",
		Version:    "v0.1.0",
		Latest:     func() (string, error) { return "v0.2.0", nil },
		Download: func(_ string, out, asset string) error {
			body := []byte("new binary")
			if err := os.WriteFile(filepath.Join(out, asset), body, 0o600); err != nil {
				return err
			}
			sum := sha256.Sum256(body)
			return os.WriteFile(filepath.Join(out, "checksums.txt"), []byte(fmt.Sprintf("%x  %s\n", sum, asset)), 0o600)
		},
		Attest: func(tag, path string) error {
			attested = tag == "v0.2.0" && filepath.Base(path) == "crampon-linux-amd64"
			return nil
		},
	}
	tag, changed, err := updateBinary(o)
	if err != nil || !changed || tag != "v0.2.0" || !attested {
		t.Fatalf("tag %q, changed %v, attested %v, err %v", tag, changed, attested, err)
	}
	got, err := os.ReadFile(executable)
	if err != nil || string(got) != "new binary" {
		t.Fatalf("binary %q, err %v", got, err)
	}
	if info, _ := os.Stat(executable); info.Mode().Perm() != 0o751 {
		t.Fatalf("mode %o", info.Mode().Perm())
	}
}

func TestUpdateBinaryAlreadyCurrent(t *testing.T) {
	downloaded := false
	tag, changed, err := updateBinary(updateOptions{
		Version: "v0.2.0",
		Latest:  func() (string, error) { return "v0.2.0", nil },
		Download: func(_, _, _ string) error {
			downloaded = true
			return nil
		},
	})
	if err != nil || changed || downloaded || tag != "v0.2.0" {
		t.Fatalf("tag %q, changed %v, downloaded %v, err %v", tag, changed, downloaded, err)
	}
}

func TestVerifyChecksumRejectsMismatch(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "crampon-linux-amd64")
	checksums := filepath.Join(dir, "checksums.txt")
	if err := os.WriteFile(path, []byte("bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(checksums, []byte(fmt.Sprintf("%064x  crampon-linux-amd64\n", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := verifyChecksum(path, checksums, "crampon-linux-amd64"); err == nil {
		t.Fatal("mismatched checksum accepted")
	}
}

func TestUpdateBinaryNeverDowngrades(t *testing.T) {
	for _, latest := range []string{"v0.1.9", "v0.2.0-rc.3", "v0.2.0"} {
		tag, changed, err := updateBinary(updateOptions{
			Version:  "v0.2.0",
			Latest:   func() (string, error) { return latest, nil },
			Download: func(_, _, _ string) error { t.Fatal("downloaded"); return nil },
		})
		if err != nil || changed || tag != latest {
			t.Fatalf("%s: tag %q, changed %v, err %v", latest, tag, changed, err)
		}
	}
	for _, v := range []string{"v0.2.0-17-g8f43d2e", "v0.2.0-dirty", "devel", "8f43d2e"} {
		if _, _, err := updateBinary(updateOptions{Version: v, Latest: func() (string, error) { return "v0.2.0", nil }}); err == nil {
			t.Fatalf("a source build %s was replaced by a release", v)
		}
	}
	if _, _, err := updateBinary(updateOptions{Version: "v0.1.0", Latest: func() (string, error) { return "v1.0.0/../x", nil }}); err == nil {
		t.Fatal("invalid tag accepted")
	}
}
