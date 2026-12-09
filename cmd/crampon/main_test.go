package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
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
