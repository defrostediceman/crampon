package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"flag"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/defrostediceman/crampon/internal/config"
)

func TestValidateJSONReportsEachError(t *testing.T) {
	p := filepath.Join(t.TempDir(), "image.toml")
	body := "schema_version = 1\n[image]\nname = \"test\"\nformat = \"img\"\n[alpine]\nbranch = \"nope\"\n"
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
	got := containerBuildArgs(cfg, "crampon:dev", false, []string{"image.arch=aarch64"})
	want := []string{
		"run", "--rm", "--privileged", "--workdir", "/work/project",
		"--volume", "/work/project:/work/project",
		"--volume", "crampon-cache:/root/.cache/crampon",
		"crampon:dev", "build", "--set", "image.arch=aarch64", "/work/project/image.toml",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("args\n%q\nwant\n%q", got, want)
	}

	cfg.Image.OutputDir = "/output/image"
	got = containerBuildArgs(cfg, "image:v1", true, nil)
	if !slices.Contains(got, "/work/project:/work/project") || !slices.Contains(got, "/output:/output") || slices.Contains(got, "crampon-cache:/root/.cache/crampon") {
		t.Fatalf("separate output args: %q", got)
	}
}

func TestContainerImage(t *testing.T) {
	for v, want := range map[string]string{
		"v0.2.0":            "ghcr.io/defrostediceman/crampon:v0.2.0",
		"v0.3.0-rc.1":       "ghcr.io/defrostediceman/crampon:v0.3.0-rc.1",
		"v1.0.0-rc-1":       "ghcr.io/defrostediceman/crampon:v1.0.0-rc-1",
		"v0.2.0-12-gabc123": "crampon:dev",
		"v0.2.0-dirty":      "crampon:dev",
		"v1.0.0-rc.01":      "crampon:dev",
		"devel":             "crampon:dev",
	} {
		if got := containerImage(v); got != want {
			t.Errorf("containerImage(%q) = %q, want %q", v, got, want)
		}
	}
}

func TestRuntimeNeedsContainerMode(t *testing.T) {
	for _, arg := range []string{"--runtime=podman", "--image=example"} {
		var stdout, stderr bytes.Buffer
		if code := run([]string{"build", arg}, &stdout, &stderr); code != 2 {
			t.Fatalf("%s: exit code %d, stderr %s", arg, code, stderr.String())
		}
	}
}

func TestHelpDescribesTheOptions(t *testing.T) {
	for command, want := range map[string]string{
		"new": "usage: crampon new [config]\n", "validate": "machine-readable", "build": "downloaded packages",
		"test": "to wait for the boot", "flash": "do not ask", "imager": "people will download", "update": "usage: crampon update\n",
	} {
		var stdout, stderr bytes.Buffer
		if code := run([]string{command, "--help"}, &stdout, &stderr); code != 0 || stderr.Len() > 0 || !strings.Contains(stdout.String(), want) {
			t.Errorf("%s: exit code %d, stdout %q, stderr %q", command, code, stdout.String(), stderr.String())
		}
		stdout.Reset()
		if usage(&stdout); !strings.Contains(stdout.String(), "\n  "+command+" ") {
			t.Errorf("crampon --help leaves out %s", command)
		}
	}
}

func TestWrongArgumentsAreNamed(t *testing.T) {
	for want, args := range map[string][]string{
		`unexpected argument "image.toml"`:         {"validate", "--set", "image.format", "raw", "image.toml"},
		`unexpected argument "now"`:                {"update", "now"},
		"flag provided but not defined: -nonsense": {"build", "--nonsense"},
	} {
		var stdout, stderr bytes.Buffer
		if code := run(args, &stdout, &stderr); code != 2 || stdout.Len() > 0 || strings.Count(stderr.String(), want) != 1 || strings.Count(stderr.String(), "usage: ") != 1 {
			t.Errorf("%q: exit code %d, stderr %q", args, code, stderr.String())
		}
	}
}

// The client must be signalled, not killed, so it can stop the container.
func TestRunForwardingSignals(t *testing.T) {
	script := `trap 'echo stopped; exit 7' TERM; echo ready; while :; do sleep 0.05; done`
	ready, stdout := io.Pipe()
	result := make(chan int, 1)
	var out bytes.Buffer
	go func() {
		result <- runForwardingSignals(exec.Command("sh", "-c", script), io.MultiWriter(stdout, &out), io.Discard)
		stdout.Close()
	}()
	if line, err := bufio.NewReader(ready).ReadString('\n'); err != nil || line != "ready\n" {
		t.Fatalf("client did not start: %q %v", line, err)
	}
	go func() { _, _ = io.Copy(io.Discard, ready) }()
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if code := <-result; code != 7 || !strings.Contains(out.String(), "stopped") {
		t.Fatalf("exit code %d, output %q: the client was not allowed to stop itself", code, out.String())
	}
	if code := runForwardingSignals(exec.Command("sh", "-c", "kill -KILL $$"), io.Discard, io.Discard); code != 137 {
		t.Fatalf("a killed client gave exit code %d, want 137", code)
	}
}
