package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadMinimal(t *testing.T) {
	cfg, err := Load(filepath.Join("..", "..", "examples", "minimal.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Image.Name != "alpine-minimal" || cfg.Kernel.Flavour != "virt" {
		t.Fatalf("unexpected config: %#v", cfg)
	}
	if !filepath.IsAbs(cfg.Image.OutputDir) {
		t.Fatalf("output path is not absolute: %s", cfg.Image.OutputDir)
	}
}

func TestUnknownFieldRejected(t *testing.T) {
	p := writeConfig(t, minimal+"\n[wat]\nnope = true\n")
	_, err := Load(p)
	if err == nil || !strings.Contains(err.Error(), "strict mode") {
		t.Fatalf("expected strict-decoding error, got %v", err)
	}
}

func TestSourceCannotEscape(t *testing.T) {
	d := t.TempDir()
	outside := filepath.Join(filepath.Dir(d), "outside")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(outside) })
	p := filepath.Join(d, "image.toml")
	body := minimal + "\n[[files]]\nsource = \"../outside\"\ndestination = \"/opt/x\"\n"
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(p)
	if err == nil || !strings.Contains(err.Error(), "escapes") {
		t.Fatalf("expected escape error, got %v", err)
	}
}

func TestSourceSymlinkRejected(t *testing.T) {
	d := t.TempDir()
	target := filepath.Join(d, "target")
	if err := os.WriteFile(target, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("target", filepath.Join(d, "link")); err != nil {
		t.Fatal(err)
	}
	body := minimal + "\n[[files]]\nsource = \"link\"\ndestination = \"/opt/x\"\n"
	p := filepath.Join(d, "image.toml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(p)
	if err == nil || !strings.Contains(err.Error(), "symlinks are not allowed") {
		t.Fatalf("expected symlink error, got %v", err)
	}
}

func TestInvalidConfigurations(t *testing.T) {
	tests := map[string]string{
		"point release":        strings.Replace(minimal, `branch = "v3.25"`, `branch = "v3.25.1"`, 1),
		"stable testing":       strings.Replace(minimal, `branch = "v3.25"`, "branch = \"v3.25\"\nrepositories = [\"main\", \"testing\"]", 1),
		"bios":                 strings.Replace(minimal, "[boot]", "[boot]\nmode = \"bios\"", 1),
		"unsupported arch":     strings.Replace(minimal, `name = "test"`, "name = \"test\"\narch = \"aarch64\"", 1),
		"malformed package":    strings.Replace(minimal, `branch = "v3.25"`, "branch = \"v3.25\"\npackages = [\"--root\"]", 1),
		"reserved destination": minimal + "\n[[files]]\ncontent = \"x\"\ndestination = \"/boot/x\"\n",
		"missing content":      minimal + "\n[[files]]\ndestination = \"/opt/x\"\n",
	}
	for name, body := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := Load(writeConfig(t, body)); err == nil {
				t.Fatal("invalid configuration succeeded")
			}
		})
	}
}

func TestParseSize(t *testing.T) {
	for in, want := range map[string]uint64{"1GiB": 1 << 30, "512MiB": 512 << 20, "42": 42} {
		got, err := ParseSize(in)
		if err != nil || got != want {
			t.Errorf("ParseSize(%q)=(%d,%v), want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"0", "-1GiB", "1GB", "18446744073709551615GiB"} {
		if _, err := ParseSize(in); err == nil {
			t.Errorf("ParseSize(%q) succeeded", in)
		}
	}
}

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "image.toml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

const minimal = `schema_version = 1
[image]
name = "test"
[alpine]
branch = "v3.25"
[kernel]
[boot]
[system]
[network]
[ssh]
[services]
`
