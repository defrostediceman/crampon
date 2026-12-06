package build

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

const goodSum = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func writeManifest(t *testing.T, dir, file, format, arch string) {
	t.Helper()
	m := `{"effective": {"architecture": "` + arch + `", "format": "` + format + `"}, "image": {"file": "` + file + `", "sha256": "` + goodSum + `"}}`
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(m), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestResolveTestTarget(t *testing.T) {
	dir := t.TempDir()
	writeManifest(t, dir, "disk.vhdx", "vhdx", "aarch64")
	image := filepath.Join(dir, "disk.vhdx")
	if err := os.WriteFile(image, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{dir, image} {
		got, err := ResolveTestTarget(target, nil)
		if err != nil || got.Image != image || got.Arch != "aarch64" || got.Format != "vhdx" || got.SHA256 != goodSum {
			t.Fatalf("%s: %+v %v", target, got, err)
		}
	}
}

func TestResolveTestTargetRejectsHostileManifests(t *testing.T) {
	for name, m := range map[string][3]string{
		"traversing file":   {"../../etc/shadow", "qcow2", "x86_64"},
		"absolute file":     {"/etc/shadow", "qcow2", "x86_64"},
		"traversing format": {"disk.img", "/../../../etc/cron.d/x", "x86_64"},
		"unknown arch":      {"disk.img", "qcow2", "riscv64"},
	} {
		dir := t.TempDir()
		writeManifest(t, dir, m[0], m[1], m[2])
		if _, err := ResolveTestTarget(dir, nil); err == nil {
			t.Fatalf("%s: accepted", name)
		}
	}
}

func TestCopyFileOnlyCopiesRegularFiles(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	if err := os.WriteFile(src, []byte("image"), 0o600); err != nil {
		t.Fatal(err)
	}
	sum, err := copyFile(src, filepath.Join(dir, "copy"))
	want := sha256.Sum256([]byte("image"))
	if err != nil || sum != hex.EncodeToString(want[:]) {
		t.Fatalf("copy: %s %v", sum, err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(src, link); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(dir, "fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{link, fifo} {
		if _, err := copyFile(bad, filepath.Join(dir, "x-"+filepath.Base(bad))); err == nil {
			t.Fatalf("%s: copied", bad)
		}
	}
}

func TestCopySeedTakesOnlySeedFiles(t *testing.T) {
	src := t.TempDir()
	for name, data := range map[string]string{"user-data": "#!/bin/sh\n", "meta-data": "instance-id: x\n", "secret": "no"} {
		if err := os.WriteFile(filepath.Join(src, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	dst, err := copySeed(src, filepath.Join(t.TempDir(), "cidata"))
	if err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(dst)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if strings.Join(names, ",") != "meta-data,user-data" {
		t.Fatalf("seed copy holds %v", names)
	}
	if _, err := copySeed(t.TempDir(), filepath.Join(t.TempDir(), "cidata")); err == nil {
		t.Fatal("an empty seed directory must be rejected")
	}
}
