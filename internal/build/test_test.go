package build

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveTestTarget(t *testing.T) {
	dir := t.TempDir()
	manifest := `{"effective": {"architecture": "aarch64", "format": "vhdx"}, "image": {"file": "disk.vhdx"}}`
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	image := filepath.Join(dir, "disk.vhdx")
	if err := os.WriteFile(image, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{dir, image} {
		got, err := ResolveTestTarget(target)
		if err != nil || got.Image != image || got.Arch != "aarch64" || got.Format != "vhdx" {
			t.Fatalf("%s: %+v %v", target, got, err)
		}
	}
	other := filepath.Join(dir, "other.qcow2")
	if err := os.WriteFile(other, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveTestTarget(other); err == nil {
		t.Fatal("an image the manifest does not describe must be rejected")
	}
}
