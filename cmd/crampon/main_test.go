package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/defrostediceman/crampon/internal/config"
)

func TestValidateJSONReportsEachError(t *testing.T) {
	p := filepath.Join(t.TempDir(), "image.toml")
	body := "schema_version = 1\n[image]\nname = \"test\"\nformat = \"iso\"\n[alpine]\nbranch = \"nope\"\n"
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := run([]string{"validate", "--json", p}, &stdout, &stderr); code != 2 {
		t.Fatalf("exit code %d, stderr %s", code, stderr.String())
	}
	var result config.JSONResult
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Valid || len(result.Diagnostics) != 2 || result.Effective != nil || result.DeferredChecks == nil {
		t.Fatalf("unexpected result: %s", stdout.String())
	}
}

func TestParseArgsTakesFlagsAfterTheConfig(t *testing.T) {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	expect := fs.String("expect", "", "")
	timeout := fs.Int("timeout", 0, "")
	args, err := parseArgs(fs, []string{"--timeout", "5", "image.toml", "--expect", "ok"})
	if err != nil || len(args) != 1 || args[0] != "image.toml" || *expect != "ok" || *timeout != 5 {
		t.Fatalf("args %q, expect %q, timeout %d, err %v", args, *expect, *timeout, err)
	}
}

func TestParseArgsStopsAtDoubleDash(t *testing.T) {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	fs.String("set", "", "")
	args, err := parseArgs(fs, []string{"--", "a.toml", "--set", "x"})
	if err != nil || len(args) != 3 || args[2] != "x" {
		t.Fatalf("args %q, err %v", args, err)
	}
}

func TestContainerBuildArgs(t *testing.T) {
	cfg := &config.Config{
		SourceDir:  "/work/project",
		SourcePath: "/work/project/image.toml",
		Image:      config.Image{OutputDir: "/work/project/dist/image"},
	}
	got := containerBuildArgs(cfg, "podman", "crampon:dev", false, []string{"image.arch=aarch64"})
	want := []string{
		"run", "--rm", "--privileged", "--workdir", "/work/project",
		"--volume", "/work/project:/work/project:z",
		"--volume", "crampon-cache:/root/.cache/crampon",
		"crampon:dev", "build", "--set", "image.arch=aarch64", "/work/project/image.toml",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("args\n%q\nwant\n%q", got, want)
	}

	cfg.Image.OutputDir = "/output/image"
	got = containerBuildArgs(cfg, "docker", "image:v1", true, nil)
	if !slices.Contains(got, "/work/project:/work/project") || !slices.Contains(got, "/output:/output") || slices.Contains(got, "crampon-cache:/root/.cache/crampon") {
		t.Fatalf("separate output args: %q", got)
	}
}

func TestContainerImage(t *testing.T) {
	for v, want := range map[string]string{
		"v0.2.0":            "ghcr.io/defrostediceman/crampon:v0.2.0",
		"v0.3.0-rc.1":       "ghcr.io/defrostediceman/crampon:v0.3.0-rc.1",
		"v0.2.0-12-gabc123": "crampon:dev",
		"devel":             "crampon:dev",
	} {
		if got := containerImage(v); got != want {
			t.Errorf("containerImage(%q) = %q, want %q", v, got, want)
		}
	}
}

func TestRuntimeNeedsContainerMode(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"build", "--runtime", "podman"}, &stdout, &stderr); code != 2 {
		t.Fatalf("exit code %d, stderr %s", code, stderr.String())
	}
}
