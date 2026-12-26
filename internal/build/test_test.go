package build

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/defrostediceman/crampon/internal/config"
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

// ociArchive writes a minimal OCI archive; tamper changes the layer's bytes
// after its digest is taken.
func ociArchive(t *testing.T, tamper bool, manifests int) string {
	t.Helper()
	digest := func(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }
	layer := []byte("layer")
	config := []byte(`{}`)
	m := []byte(`{"config":{"digest":"sha256:` + digest(config) + `"},"layers":[{"digest":"sha256:` + digest(layer) + `"}]}`)
	var entries []string
	for i := 0; i < manifests; i++ {
		entries = append(entries, `{"digest":"sha256:`+digest(m)+`"}`)
	}
	index := []byte(`{"manifests":[` + strings.Join(entries, ",") + `]}`)
	files := map[string][]byte{
		"oci-layout": []byte(`{"imageLayoutVersion":"1.0.0"}`), "index.json": index,
		"blobs/sha256/" + digest(config): config, "blobs/sha256/" + digest(m): m, "blobs/sha256/" + digest(layer): layer,
	}
	if tamper {
		files["blobs/sha256/"+digest(layer)] = []byte("other")
	}
	p := filepath.Join(t.TempDir(), "image.tar")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(f)
	for name, data := range files {
		if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: 0o644, Size: int64(len(data))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(tw.Close(), f.Close()); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestVerifyOCI(t *testing.T) {
	if err := verifyOCI(ociArchive(t, false, 1)); err != nil {
		t.Fatalf("a valid archive failed: %v", err)
	}
	if err := verifyOCI(ociArchive(t, true, 1)); err == nil {
		t.Fatal("a tampered blob passed")
	}
	if err := verifyOCI(ociArchive(t, false, 0)); err == nil {
		t.Fatal("an index without a manifest passed")
	}
}

func TestResolveTestTargetTakesOCI(t *testing.T) {
	dir := t.TempDir()
	writeManifest(t, dir, "image.tar", "oci", "x86_64")
	if got, err := ResolveTestTarget(dir, nil); err != nil || got.Format != "oci" {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestLoadedRef(t *testing.T) {
	for out, want := range map[string]string{
		"Getting image source signatures\nLoaded image: localhost/web:1.0\n": "localhost/web:1.0",
		"Loaded image: web:1.0\n":              "web:1.0",
		"Loaded image(s): localhost/web:1.0\n": "localhost/web:1.0",
		"Loaded image ID: sha256:abc\n":        "sha256:abc",
		"nothing\n":                            "",
	} {
		if got := loadedRef(out); got != want {
			t.Errorf("%q: %q", out, got)
		}
	}
}

// A configuration's test must boot what that configuration builds, not an
// earlier build into the same directory with another architecture.
func TestResolveTestTargetChecksTheConfiguration(t *testing.T) {
	dir := t.TempDir()
	conf := filepath.Join(dir, "image.toml")
	if err := os.WriteFile(conf, []byte("schema_version = 1\n[image]\nname = \"t\"\noutput_dir = \"out\"\nformat = \"raw\"\n[alpine]\nbranch = \"v3.25\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(conf)
	if err != nil {
		t.Fatal(err)
	}
	out := cfg.Image.OutputDir
	if err := os.MkdirAll(out, 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(s config.Summary) {
		t.Helper()
		data, err := json.Marshal(map[string]any{"config_sha256": cfg.SourceSHA256, "effective": s, "image": map[string]string{"file": "disk.raw", "sha256": goodSum}})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(out, "manifest.json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(cfg.Summary())
	if got, err := ResolveTestTarget(conf, nil); err != nil || got.Arch != "x86_64" {
		t.Fatalf("the configuration's own build: %+v %v", got, err)
	}
	if _, err := ResolveTestTarget(conf, []string{"image.arch=aarch64"}); err == nil || !strings.Contains(err.Error(), `its architecture "x86_64", not "aarch64"`) {
		t.Fatalf("an x86_64 build tested as aarch64: %v", err)
	}
	if _, err := ResolveTestTarget(conf, []string{`alpine.packages=["curl"]`}); err == nil || !strings.Contains(err.Error(), "build it first") {
		t.Fatalf("a build without the packages asked for: %v", err)
	}
	moved := cfg.Summary()
	moved.OutputDir = "/elsewhere"
	write(moved)
	if _, err := ResolveTestTarget(conf, nil); err != nil {
		t.Fatalf("a project that moved: %v", err)
	}
	if _, err := ResolveTestTarget(conf, []string{"boot.serial_console=false"}); err == nil || strings.Contains(err.Error(), "serial") {
		t.Fatalf("a build with other consoles: %v", err)
	}
	pi := cfg.Summary()
	pi.Kernel = "linux-rpi@latest"
	write(pi)
	if _, err := ResolveTestTarget(out, nil); err == nil || !strings.Contains(err.Error(), "Raspberry Pi") {
		t.Fatalf("a Raspberry Pi image: %v", err)
	}
	write(moved)
	if err := os.WriteFile(conf, []byte("schema_version = 1\n[image]\nname = \"t\"\noutput_dir = \"out\"\nformat = \"raw\"\n[alpine]\nbranch = \"v3.25\"\n[network]\nmode = \"none\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveTestTarget(conf, nil); err == nil || !strings.Contains(err.Error(), "has changed since") {
		t.Fatalf("a setting that the summary leaves out: %v", err)
	}
	// an output directory is tested as it is
	if _, err := ResolveTestTarget(out, nil); err != nil {
		t.Fatal(err)
	}
}

func TestResolveTestTargetNeedsTheSerialConsole(t *testing.T) {
	dir := t.TempDir()
	conf := filepath.Join(dir, "image.toml")
	if err := os.WriteFile(conf, []byte("schema_version = 1\n[image]\nname = \"t\"\n[alpine]\nbranch = \"v3.25\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ set, want string }{
		{"system.physical=true", "--set boot.serial_console=true"},
		{"image.format=oci", ""},
		{"image.format=qcow2", ""},
	} {
		overrides := []string{tc.set}
		cfg, err := config.LoadWith(conf, overrides)
		if err != nil {
			t.Fatal(err)
		}
		_ = os.RemoveAll(cfg.Image.OutputDir)
		if _, err := ResolveTestTarget(conf, overrides); err == nil || !strings.HasSuffix(err.Error(), "run crampon build first") {
			t.Fatalf("%s, not built: %v", tc.set, err)
		}
		data, err := json.Marshal(map[string]any{"config_sha256": cfg.SourceSHA256, "effective": cfg.Summary(), "image": map[string]string{"file": "image", "sha256": goodSum}})
		if err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(os.MkdirAll(cfg.Image.OutputDir, 0o700), os.WriteFile(filepath.Join(cfg.Image.OutputDir, "manifest.json"), data, 0o600)); err != nil {
			t.Fatal(err)
		}
		if _, err := ResolveTestTarget(conf, overrides); (tc.want == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", tc.set, err)
		}
	}
}

func TestSameCertificate(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "db.crt"), []byte("configured"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{SourceDir: dir}
	cfg.Boot.SecureBoot.Certificate = "db.crt"
	if err := sameCertificate("configured", cfg); err != nil {
		t.Fatal(err)
	}
	if err := sameCertificate("rotated", cfg); err == nil {
		t.Fatal("an image signed with another key")
	}
}

// An OCI image has no disk, kernel or boot loader, and a build recorded by an
// older crampon, with them, is still the build its configuration asks for.
func TestOCISummary(t *testing.T) {
	conf := filepath.Join(t.TempDir(), "oci.toml")
	if err := os.WriteFile(conf, []byte("schema_version = 1\n[image]\nname = \"t\"\nformat = \"oci\"\n[alpine]\nbranch = \"v3.25\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(conf)
	if err != nil {
		t.Fatal(err)
	}
	s := cfg.Summary()
	if s.Size == "" || s.Kernel != "" || s.Boot != "" {
		t.Fatalf("OCI summary %+v", s)
	}
	data, err := json.Marshal(s)
	if err != nil || strings.Contains(string(data), "kernel") || strings.Contains(string(data), `"boot"`) {
		t.Fatalf("OCI summary as JSON %s (%v)", data, err)
	}
	old := s
	old.Kernel, old.Boot = "linux-virt@latest", "uefi/grub"
	if err := sameBuild(old, s); err != nil {
		t.Fatalf("an older crampon's OCI build: %v", err)
	}
	old.Architecture = "aarch64"
	if err := sameBuild(old, s); err == nil {
		t.Fatal("an OCI build for another architecture passed")
	}
}
