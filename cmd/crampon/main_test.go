package main

import (
	"bytes"
	"encoding/json"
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
