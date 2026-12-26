package main

import (
	"bufio"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/defrostediceman/crampon/internal/config"
)

func TestWizardSaysWhatIsNext(t *testing.T) {
	dir := t.TempDir()
	key := filepath.Join(dir, "key.pub")
	if err := os.WriteFile(key, []byte("ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAABAgMEBQYHCAkKCwwNDg8QERITFBUWFxgZGhscHR4f a@b\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// a build that cannot start
	if err := os.MkdirAll(filepath.Join(dir, "dist", "vm"), 0o755); err != nil {
		t.Fatal(err)
	}
	for build, want := range map[string]int{"n": 0, "y": 3} {
		answers := filepath.Join(dir, "answers")
		if err := os.WriteFile(answers, []byte("1\nvm\n"+key+"\nada\n\n\n\n\n"+build+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		stdin, err := os.Open(answers)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, build+".toml")
		var stdout, stderr strings.Builder
		code := newConfig([]string{path}, stdin, &stdout, &stderr)
		_ = stdin.Close()
		if next := "Next: crampon build " + path + "\nThen: crampon test " + path + "\nLog in with: ssh ada@ADDRESS, then doas sh to become root\n"; code != want || !strings.HasSuffix(stdout.String(), next) {
			t.Errorf("%s: exit code %d, stdout %s, stderr %s", build, code, stdout.String(), stderr.String())
		}
		if build == "y" && !strings.Contains(stderr.String(), "already exists: remove it, or set another image.output_dir") {
			t.Errorf("stderr %s", stderr.String())
		}
	}
}

func TestWizard(t *testing.T) {
	key := filepath.Join(t.TempDir(), "key.pub")
	private := filepath.Join(t.TempDir(), "key")
	empty := filepath.Join(t.TempDir(), "empty.pub")
	for p, content := range map[string]string{
		key:     "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAABAgMEBQYHCAkKCwwNDg8QERITFBUWFxgZGhscHR4f a@b\n",
		private: "-----BEGIN OPENSSH PRIVATE KEY-----\n",
		empty:   "",
	} {
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, c := range map[string]struct {
		answers []string
		check   func(*config.Config) bool
	}{
		"vm": {[]string{"", "", "none", "", "", "", ""}, func(c *config.Config) bool {
			return c.Image.Format == "qcow2" && c.Boot.ConsoleAutologin && !c.SSH.Enabled
		}},
		// a bad answer to each question comes first
		"raspberry pi": {[]string{
			"6", "3", "a/b", "pi", "Home \"5\" #1", "short", "correct horse", "uk", "gb",
			private, empty, key, "root", "ada", "maybe", "", "a b;c", "htop doas", "nginx", "docker.io/library/nginx:1.29", "big", "",
		}, func(c *config.Config) bool {
			return c.IsRaspberryPi() && c.HasWiFi() && c.HasPodman() && c.Users[0].Name == "ada" && !c.Boot.ConsoleAutologin
		}},
		"live iso": {[]string{"5", "rescue", "", "none", "", "ddrescue"}, func(c *config.Config) bool {
			return c.IsISO() && c.System.Physical && !c.System.GrowRoot && c.Boot.ConsoleAutologin
		}},
		"container": {[]string{"4", "web", "nginx"}, func(c *config.Config) bool { return c.IsContainer() }},
	} {
		in := bufio.NewReader(strings.NewReader(strings.Join(c.answers, "\n") + "\n"))
		w := &wizard{in: in, tty: -1, out: io.Discard, kind: forVM, name: "alpine"}
		if err := w.run(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if rest, _ := in.ReadString('\n'); rest != "" {
			t.Errorf("%s: not every answer was read: %q", name, rest)
		}
		dir := t.TempDir()
		if err := writeNew(dir, w.files("image.toml")); err != nil {
			t.Fatal(err)
		}
		cfg, err := config.Load(filepath.Join(dir, "image.toml"))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !c.check(cfg) {
			t.Errorf("%s: got %+v", name, cfg)
		}
		if err := writeNew(dir, w.files("image.toml")); err == nil {
			t.Errorf("%s: overwrote the files", name)
		}
	}
}
