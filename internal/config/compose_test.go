package config

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func writeFiles(t *testing.T, files map[string]string) string {
	t.Helper()
	d := t.TempDir()
	for name, data := range files {
		p := filepath.Join(d, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

func TestExtendsMergesTablesAndReplacesArrays(t *testing.T) {
	base := strings.Replace(minimal, "[system]", "[system]\nhostname = \"base\"\ntimezone = \"Europe/London\"", 1) +
		"\n[[files]]\ndestination = \"/etc/a\"\ncontent = \"a\"\n"
	child := "extends = \"bases/base.toml\"\n[image]\nname = \"child\"\narch = \"aarch64\"\n[system]\nhostname = \"child\"\n[[files]]\ndestination = \"/etc/b\"\ncontent = \"b\"\n"
	d := writeFiles(t, map[string]string{"bases/base.toml": base, "image.toml": child})
	cfg, err := Load(filepath.Join(d, "image.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Image.Name != "child" || cfg.Image.Arch != "aarch64" || cfg.Alpine.Branch != "v3.25" {
		t.Fatalf("image/alpine not merged: %+v %+v", cfg.Image, cfg.Alpine)
	}
	if cfg.System.Hostname != "child" || cfg.System.Timezone != "Europe/London" {
		t.Fatalf("system table not merged key by key: %+v", cfg.System)
	}
	if len(cfg.Files) != 1 || cfg.Files[0].Destination != "/etc/b" {
		t.Fatalf("[[files]] should be replaced, got %+v", cfg.Files)
	}
	if want := []string{"bases/base.toml", "image.toml"}; !reflect.DeepEqual(cfg.SourceFiles, want) {
		t.Fatalf("source files %v, want %v", cfg.SourceFiles, want)
	}
}

func TestOverrides(t *testing.T) {
	cfg, err := LoadWith(writeConfig(t, minimal), []string{
		"image.arch=aarch64", "boot.serial_console=true", `alpine.packages=["curl", "jq"]`, "system.hostname = web-1", "image.size=2147483648",
	})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Image.Arch != "aarch64" || !*cfg.Boot.SerialConsole || cfg.System.Hostname != "web-1" ||
		!reflect.DeepEqual(cfg.Alpine.Packages, []string{"curl", "jq"}) {
		t.Fatalf("overrides not applied: %+v %+v %+v %+v", cfg.Image, cfg.Boot, cfg.System, cfg.Alpine)
	}
	if cfg.Image.Size != "2147483648" {
		t.Fatalf("a number for a text field should stay text: %q", cfg.Image.Size)
	}
	if len(cfg.Overrides) != 5 {
		t.Fatalf("overrides not recorded: %v", cfg.Overrides)
	}
	for bad, want := range map[string]string{
		"image.arch": "want table.key=value", "=x": "want table.key=value", "Image.arch=x": "want table.key=value",
		"image.output-dir=x": "_ and not -", "alpine.packages=curl": `want a list, such as 'alpine.packages=["a", "b"]'`,
		"image.name.x=y": "image.name is not a table", "image.bogus=1": "image.bogus: unknown setting",
	} {
		if _, err := LoadWith(writeConfig(t, minimal), []string{bad}); err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "line ") {
			t.Fatalf("override %q: want %q, got %v", bad, want, err)
		}
	}
}

func TestExtendsRejectsCyclesAndEscapes(t *testing.T) {
	d := writeFiles(t, map[string]string{"a.toml": "extends = \"b.toml\"\n", "b.toml": "extends = \"a.toml\"\n"})
	if _, err := Load(filepath.Join(d, "a.toml")); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("want a cycle error, got %v", err)
	}
	d = writeFiles(t, map[string]string{"sub/image.toml": "extends = \"../base.toml\"\n", "base.toml": minimal})
	if _, err := Load(filepath.Join(d, "sub", "image.toml")); err == nil || !strings.Contains(err.Error(), "copy it there") {
		t.Fatalf("want an escape error, got %v", err)
	}
}

func TestPlainConfigHashIsTheFile(t *testing.T) {
	p := writeConfig(t, "# extends is only a word in this comment\n"+minimal)
	cfg, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	sum := sha256.Sum256(b)
	if cfg.SourceSHA256 != hex.EncodeToString(sum[:]) || len(cfg.SourceFiles) != 1 {
		t.Fatalf("plain configuration should hash its own bytes: %s %v", cfg.SourceSHA256, cfg.SourceFiles)
	}
}
