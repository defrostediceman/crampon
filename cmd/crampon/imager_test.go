package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestImagerList(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	manifest := `{"effective":{"name":"pi","format":"raw","architecture":"aarch64","kernel":"linux-rpi@latest"},"image":{"file":"disk.raw","sha256":"` + strings.Repeat("a", 64) + `"}}`
	write("manifest.json", manifest)
	write("disk.raw", "0123456789")
	write("disk.raw.xz", "0123")
	entry, err := imagerEntry(dir, "https://example.org/pi/disk.raw.xz", nil)
	if err != nil {
		t.Fatal(err)
	}
	if entry["extract_size"] != int64(10) || entry["image_download_size"] != int64(4) {
		t.Errorf("sizes %d and %d", entry["extract_size"], entry["image_download_size"])
	}
	for _, link := range []string{"http://example.org/disk.raw.xz", "https://example.org/other.xz", "https://example.org", "https://example.org/pi/..", "https://example.org/manifest.json"} {
		if _, err := imagerEntry(dir, link, nil); err == nil {
			t.Errorf("accepted %s", link)
		}
	}
	write("manifest.json", strings.Replace(manifest, "linux-rpi", "linux-lts", 1))
	if _, err := imagerEntry(dir, "", nil); err == nil {
		t.Error("accepted another machine's image")
	}
}
