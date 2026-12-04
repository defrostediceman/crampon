package staging

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/defrostediceman/crampon/internal/config"
)

func TestPrepareMinimal(t *testing.T) {
	cfg, err := config.Load(filepath.Join("..", "..", "examples", "minimal.toml"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := Prepare(t.TempDir(), cfg, "v3.25")
	if err != nil {
		t.Fatal(err)
	}
	repos, err := os.ReadFile(got.Repositories)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(repos), "latest-stable") || !strings.Contains(string(repos), "/v3.25/main") {
		t.Fatalf("unexpected repositories: %s", repos)
	}
	if out, err := exec.Command("sh", "-n", got.GuestScript).CombinedOutput(); err != nil {
		t.Fatalf("generated shell is invalid: %v\n%s", err, out)
	}
}

func TestShellLiteral(t *testing.T) {
	input := "spaces '$HOME' `id` $(id)\nnewline"
	literal := sh(input)
	out, err := exec.Command("sh", "-c", "printf %s "+literal).Output()
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != input {
		t.Fatalf("literal changed: %q != %q", out, input)
	}
}
