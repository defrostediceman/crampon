package manifest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/defrostediceman/crampon/internal/alpine"
	"github.com/defrostediceman/crampon/internal/config"
)

func TestWriteChecksums(t *testing.T) {
	d := t.TempDir()
	if err := os.WriteFile(filepath.Join(d, "disk.raw"), []byte("disk"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, "manifest.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteChecksums(d, []string{"manifest.json", "disk.raw"}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(d, "SHA256SUMS"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "disk.raw") || !strings.Contains(string(b), "manifest.json") {
		t.Fatalf("bad checksums: %s", b)
	}
}

func TestNewLeavesOutTheOutputDirectory(t *testing.T) {
	image := filepath.Join(t.TempDir(), "image.tar")
	if err := os.WriteFile(image, []byte("image"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{SourceSHA256: "x", Overrides: []string{"image.output_dir=/home/me/dist/a"}, Image: config.Image{Format: "oci", OutputDir: "/home/me/dist/a"}}
	doc, err := New("v1", cfg, alpine.Resolution{}, nil, nil, Guest{}, image, Backend{})
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"manifest_version":3`) || strings.Contains(string(b), "output_dir") || cfg.Summary().OutputDir == "" {
		t.Fatalf("%s", b)
	}
}

func TestReadGuestReport(t *testing.T) {
	p := filepath.Join(t.TempDir(), "guest-report.json")
	for _, tc := range []struct {
		report       string
		kernel, disk bool
		ok           bool
	}{
		{`{"kernel_release":"7.3.8-0-virt","root_uuid":"c312554c-8eda-4d37-97d3-ccbdb91cc3ae"}`, true, true, true},
		// A UKI has a kernel and no root file system on a disk.
		{`{"kernel_release":"7.3.8-0-virt","root_uuid":""}`, true, false, true},
		{`{"kernel_release":"7.3.8-0-virt","root_uuid":""}`, true, true, false},
		{`{"kernel_release":"","root_uuid":""}`, true, false, false},
		{`{"kernel_release":"","root_uuid":""}`, false, false, true},
		{`{"kernel_release":"7.3.8 x","root_uuid":""}`, true, false, false},
	} {
		if err := os.WriteFile(p, []byte(tc.report), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadGuestReport(p, tc.kernel, tc.disk); (err == nil) != tc.ok {
			t.Fatalf("%s (kernel %v, disk %v): got %v", tc.report, tc.kernel, tc.disk, err)
		}
	}
}
