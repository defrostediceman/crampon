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

func TestHomeDirectoriesAreOwnedByTheUser(t *testing.T) {
	content := "x"
	u := config.User{Name: "a", UID: 1000, GID: 1000, Home: "/home/a", Shell: "/bin/ash"}
	cfg := &config.Config{Users: []config.User{u}, Files: []config.File{
		{Destination: "/home/a/.config/app/settings", Content: &content, Mode: "0644"},
		{Destination: "/opt/other", Content: &content, Mode: "0644"},
	}}
	got := strings.Join(homeDirs(cfg, u), " ")
	if got != "/home/a /home/a/.config/app /home/a/.config" {
		t.Fatalf("homeDirs() = %q", got)
	}
	if !strings.Contains(renderGuestScript(cfg), "chown 1000:1000 '/home/a/.config'\n") {
		t.Fatal("guest script does not hand the home directories to the user")
	}
}

func TestBuildHooksUseTheReapingRunner(t *testing.T) {
	cfg := &config.Config{Hooks: config.Hooks{Build: []string{"a.sh", "b.sh"}, TimeoutSeconds: 30}}
	script := renderGuestScript(cfg)
	if strings.Contains(script, "timeout -k") {
		t.Fatal("build hooks still use busybox timeout")
	}
	if strings.Count(script, "crampon_run_hook() {") != 1 || !strings.Contains(script, "crampon_run_hook 30 /mnt/build-001.sh ||") {
		t.Fatalf("unexpected hook invocation:\n%s", script)
	}
	path := filepath.Join(t.TempDir(), "configure.sh")
	if err := os.WriteFile(path, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("sh", "-n", path).CombinedOutput(); err != nil {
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
