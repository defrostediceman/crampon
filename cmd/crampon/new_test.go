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
			"5", "3", "a/b", "pi", "Home \"5\" #1", "short", "correct horse", "uk", "gb",
			private, empty, key, "root", "ada", "maybe", "", "a b;c", "htop doas", "nginx", "docker.io/library/nginx:1.29", "big", "",
		}, func(c *config.Config) bool {
			return c.IsRaspberryPi() && c.HasWiFi() && c.HasPodman() && c.Users[0].Name == "ada" && !c.Boot.ConsoleAutologin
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
