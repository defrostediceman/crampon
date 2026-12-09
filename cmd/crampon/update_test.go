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
