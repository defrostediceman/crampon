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

func TestBuildHooksHaveTimeouts(t *testing.T) {
	cfg := &config.Config{Hooks: config.Hooks{Build: []string{"a.sh", "b.sh"}, TimeoutSeconds: 30}}
	script := renderGuestScript(cfg)
	if !strings.Contains(script, "timeout -k 5 30 /bin/sh /mnt/build-001.sh ||") {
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

func TestCredentialsService(t *testing.T) {
	dir := t.TempDir()
	entry := filepath.Join(dir, "dmi", "11-0")
	if err := os.MkdirAll(entry, 0o755); err != nil {
		t.Fatal(err)
	}
	// Type 11 header: type, length 5, handle, string count; then the strings.
	strs := []string{
		"io.systemd.credential:system.hostname=from-host",
		"io.systemd.credential.binary:ssh.authorized_keys.root=c3NoLWVkMjU1MTkgQUFBQSBrZXkK",
		"io.systemd.credential:../escape=x",
		"io.systemd.credential:a/b=x",
		"other:string=x",
	}
	raw := append([]byte{11, 5, 0, 0, byte(len(strs))}, []byte(strings.Join(strs, "\x00")+"\x00\x00")...)
	if err := os.WriteFile(filepath.Join(entry, "raw"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	creds := filepath.Join(dir, "creds")
	cfg := &config.Config{System: config.System{Hostname: "image"}}
	service := strings.NewReplacer("/sys/firmware/dmi/entries", filepath.Join(dir, "dmi"), credentialsDir, creds, "/etc/hostname", filepath.Join(dir, "etc-hostname")).Replace(credentialsService(cfg))
	script := "ebegin() { :; }\neend() { :; }\nhostname() { echo \"$1\" > " + filepath.Join(dir, "hostname") + "; }\n" +
		strings.TrimPrefix(service, "#!/sbin/openrc-run\n") + "\nstart\n"
	if out, err := exec.Command("sh", "-c", script).CombinedOutput(); err != nil {
		t.Fatalf("service failed: %v\n%s", err, out)
	}
	entries, err := os.ReadDir(creds)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if got := strings.Join(names, " "); got != "ssh.authorized_keys.root system.hostname" {
		t.Fatalf("credentials = %q", got)
	}
	if key, _ := os.ReadFile(filepath.Join(creds, "ssh.authorized_keys.root")); string(key) != "ssh-ed25519 AAAA key\n" {
		t.Fatalf("decoded key = %q", key)
	}
	if host, _ := os.ReadFile(filepath.Join(dir, "hostname")); string(host) != "from-host\n" {
		t.Fatalf("hostname = %q", host)
	}
	// An image with its own /etc/hostname keeps it, as under systemd.
	if err := os.WriteFile(filepath.Join(dir, "etc-hostname"), []byte("own\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "hostname")); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("sh", "-c", script).CombinedOutput(); err != nil {
		t.Fatalf("service failed: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(dir, "hostname")); err == nil {
		t.Fatal("credential replaced the image's own hostname")
	}
}

func TestRootSSHKeysOnlyWithCredentials(t *testing.T) {
	cfg := &config.Config{SSH: config.SSH{Enabled: true, Port: 22}}
	if strings.Contains(renderGuestScript(cfg), "Match User root") {
		t.Fatal("root SSH keys enabled without import_credentials")
	}
	cfg.System.ImportCredentials = true
	if !strings.Contains(renderGuestScript(cfg), "Match User root\n\tPermitRootLogin prohibit-password\n\tAuthorizedKeysFile "+credentialsDir+"/ssh.authorized_keys.root "+credentialsDir+"/ssh.ephemeral-authorized_keys-all\n") {
		t.Fatal("import_credentials does not let root log in with the credential's keys")
	}
}
