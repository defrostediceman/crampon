package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
	"golang.org/x/term"

	"github.com/defrostediceman/crampon/internal/config"
)

// wizard asks what an image should be. The files it makes hold the answers so
// far, and every answer must leave them a valid configuration.
type wizard struct {
	in  *bufio.Reader
	tty int // the terminal to hide a passphrase on, or -1
	out io.Writer
	err error // that ended the questions

	kind                      string // "1" to "4", as listed
	name, size                string
	ssid, passphrase, country string
	user, key                 string
	autologin                 bool
	packages, images          []string
}

const (
	forVM        = "1"
	forPC        = "2"
	forPi        = "3"
	forContainer = "4"
)

// newConfig asks questions and writes a configuration from the answers.
func newConfig(args []string, stdin *os.File, stdout, stderr io.Writer) int {
	set := flag.NewFlagSet("new", flag.ContinueOnError)
	set.SetOutput(stderr)
	set.Usage = func() { fmt.Fprintln(stderr, "usage: crampon new [config]") }
	path, ok := parseTarget(set, args)
	if !ok {
		return 2
	}
	if !strings.HasSuffix(path, ".toml") {
		fmt.Fprintf(stderr, "new: %s: the name must end in .toml\n", path)
		return 2
	}
	for _, end := range []string{".toml", ".pub", ".wifi-passphrase"} {
		if p := strings.TrimSuffix(path, ".toml") + end; exists(p) {
			fmt.Fprintf(stderr, "new: %s already exists\n", p)
			return 2
		}
	}
	if err := unix.Access(filepath.Dir(path), unix.W_OK); err != nil {
		fmt.Fprintf(stderr, "new: %s: %v\n", filepath.Dir(path), err)
		return 2
	}
	w := &wizard{in: bufio.NewReader(stdin), tty: -1, out: stdout, kind: forVM, name: "alpine"}
	if term.IsTerminal(int(stdin.Fd())) {
		w.tty = int(stdin.Fd())
	}
	if err := w.run(); err != nil {
		fmt.Fprintf(stderr, "\nnew: %v; nothing was written\n", err)
		return 1
	}
	files := w.files(filepath.Base(path))
	if err := writeNew(filepath.Dir(path), files); err != nil {
		fmt.Fprintf(stderr, "new: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "\nWrote %s. Every setting is described in\nhttps://github.com/defrostediceman/crampon/blob/main/docs/configuration.md\n", path)
	if w.ssid != "" {
		fmt.Fprintf(stdout, "The Wi-Fi passphrase is in %s.wifi-passphrase: keep that file and the image secret.\n", strings.TrimSuffix(path, ".toml"))
	}
	next := map[string]string{
		forVM:        "crampon test " + path,
		forPC:        "sudo crampon flash " + path,
		forPi:        "sudo crampon flash " + path,
		forContainer: "podman load -i " + filepath.Join(filepath.Dir(path), "dist", w.name, "image.tar"),
	}[w.kind]
	now := true
	if w.yes("Build it now?", &now); w.err != nil || !now {
		fmt.Fprintf(stdout, "Next: crampon build %s\nThen: %s\n", path, next)
		return 0
	}
	if code := build([]string{path}, stdout, stderr); code != 0 {
		return code
	}
	fmt.Fprintf(stdout, "Next: %s\n", next)
	return 0
}

func (w *wizard) run() error {
	fmt.Fprint(w.out, `Answer a few questions to configure an image. Enter takes the answer in [brackets].

What is the image for?
  1  a virtual machine
  2  a PC or server, on a USB drive
  3  a Raspberry Pi, on an SD card
  4  a container
`)
	w.ask("Number", w.kind, func(s string) error {
		if len(s) != 1 || !strings.Contains("1234", s) {
			return errors.New("answer 1, 2, 3 or 4")
		}
		w.kind = s
		return nil
	})
	w.ask("Name", w.name, func(s string) error { w.name = s; return nil })
	if w.kind == forPC || w.kind == forPi {
		w.askWiFi()
	}
	if w.kind != forContainer {
		w.askLogin()
	}
	w.ask("Alpine packages to add, separated by spaces", "", func(s string) error {
		w.packages = strings.Fields(s)
		return nil
	})
	if w.kind == forContainer {
		return w.err
	}
	w.ask("Container images to build in, such as docker.io/library/nginx:1.29", "", func(s string) error {
		w.images = strings.Fields(s)
		return nil
	})
	size := "2GiB"
	if len(w.images) > 0 {
		size = "8GiB"
	} else if w.kind == forPC {
		size = "4GiB"
	}
	w.ask("Size of the image, which grows to fill its disk", size, func(s string) error { w.size = s; return nil })
	return w.err
}

func (w *wizard) askWiFi() {
	// These stand in until their questions, as a network needs all three.
	w.passphrase, w.country = "placeholder", "GB"
	w.ask("Wi-Fi network to join, or nothing for a cable", "", func(s string) error { w.ssid = s; return nil })
	if w.ssid == "" {
		return
	}
	w.repeat("Its passphrase", "", func(s string) error { w.passphrase = s; return nil }, w.hidden)
	w.ask("Country it is in, whose radio rules apply, such as GB", "", func(s string) error {
		w.country = strings.ToUpper(s)
		return nil
	})
}

func (w *wizard) askLogin() {
	def := "none"
	home, _ := os.UserHomeDir()
	for _, name := range []string{"id_ed25519.pub", "id_ecdsa.pub", "id_rsa.pub"} {
		if p := filepath.Join(home, ".ssh", name); def == "none" {
			if _, err := os.Stat(p); err == nil {
				def = p
			}
		}
	}
	w.ask("Your SSH public key file, or none for no SSH", def, func(s string) error {
		w.user, w.key = "", ""
		if s == "none" {
			return nil
		}
		if rest, ok := strings.CutPrefix(s, "~/"); ok {
			s = filepath.Join(home, rest)
		}
		b, err := os.ReadFile(s)
		w.user, w.key = "operator", string(b)
		return err
	})
	if w.key != "" {
		w.ask("User to log in as", w.user, func(s string) error { w.user = s; return nil })
	}
	w.autologin = w.key == ""
	w.yes("Give anyone at its screen a root shell, without a password?", &w.autologin)
}

// ask repeats a question until set accepts the answer and the configuration
// made of the answers so far is valid.
func (w *wizard) ask(question, def string, set func(string) error) {
	w.repeat(question, def, set, w.line)
}

func (w *wizard) repeat(question, def string, set func(string) error, read func() (string, error)) {
	for w.err == nil {
		if def != "" {
			fmt.Fprintf(w.out, "%s [%s]: ", question, def)
		} else {
			fmt.Fprintf(w.out, "%s: ", question)
		}
		answer, err := read()
		if err != nil {
			w.err = err
			return
		}
		if answer == "" {
			answer = def
		}
		if err = set(answer); err == nil {
			err = w.check()
		}
		if err == nil {
			return
		}
		fmt.Fprintln(w.out, err)
	}
}

func (w *wizard) yes(question string, answer *bool) {
	def := "n"
	if *answer {
		def = "y"
	}
	w.ask(question+" y or n", def, func(s string) error {
		switch strings.ToLower(s) {
		case "y", "yes":
			*answer = true
		case "n", "no":
			*answer = false
		default:
			return errors.New("answer y or n")
		}
		return nil
	})
}

func (w *wizard) line() (string, error) {
	line, err := w.in.ReadString('\n')
	if err != nil {
		return "", errors.New("no more answers")
	}
	return strings.TrimSpace(line), nil
}

// hidden reads a line without showing it, and shows typing again if the user
// interrupts.
func (w *wizard) hidden() (string, error) {
	if w.tty < 0 {
		return w.line()
	}
	state, err := term.GetState(w.tty)
	if err != nil {
		return "", err
	}
	interrupted := make(chan os.Signal, 1)
	signal.Notify(interrupted, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer func() { signal.Stop(interrupted); close(interrupted) }()
	go func() {
		if _, ok := <-interrupted; ok {
			_ = term.Restore(w.tty, state)
			os.Exit(130)
		}
	}()
	b, err := term.ReadPassword(w.tty)
	fmt.Fprintln(w.out)
	return string(b), err
}

// check loads the configuration made of the answers so far, as a build does.
func (w *wizard) check() error {
	// An interruption waits for the files to go, as one may hold a passphrase.
	interrupted := make(chan os.Signal, 1)
	signal.Notify(interrupted, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer func() {
		signal.Stop(interrupted)
		select {
		case <-interrupted:
			os.Exit(130)
		default:
		}
	}()
	dir, err := os.MkdirTemp("", "crampon-new-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	if err := writeNew(dir, w.files("image.toml")); err != nil {
		return err
	}
	_, err = config.Load(filepath.Join(dir, "image.toml"))
	return err
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

type newFile struct {
	name, content string
	mode          os.FileMode
}

// writeNew writes files, or none if one of them exists.
func writeNew(dir string, files []newFile) error {
	for _, f := range files {
		if exists(filepath.Join(dir, f.name)) {
			return fmt.Errorf("%s already exists; nothing was written", filepath.Join(dir, f.name))
		}
	}
	for _, f := range files {
		out, err := os.OpenFile(filepath.Join(dir, f.name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, f.mode)
		if err != nil {
			return err
		}
		_, err = out.WriteString(f.content)
		if err := errors.Join(err, out.Close()); err != nil {
			return err
		}
	}
	return nil
}

// files are the configuration, called name, and the files it refers to.
func (w *wizard) files(name string) []newFile {
	var b strings.Builder
	files := []newFile{}
	keys, passphrase := strings.TrimSuffix(name, ".toml")+".pub", strings.TrimSuffix(name, ".toml")+".wifi-passphrase"
	arch := "x86_64"
	if runtime.GOARCH == "arm64" || w.kind == forPi {
		arch = "aarch64"
	}
	format := map[string]string{forVM: "qcow2", forPC: "raw", forPi: "raw", forContainer: "oci"}[w.kind]
	fmt.Fprintf(&b, "schema_version = 1\n\n[image]\nname = %q\narch = %q\nformat = %q\n", w.name, arch, format)
	if w.size != "" {
		fmt.Fprintf(&b, "size = %q\n", w.size)
	}
	packages, services := w.packages, []string{}
	switch w.kind {
	case forVM:
		packages, services = append([]string{"qemu-guest-agent"}, packages...), []string{"qemu-guest-agent"}
	case forPi:
		services = []string{"ntpd"}
	}
	if w.key != "" {
		packages = append([]string{"doas"}, packages...)
	}
	fmt.Fprintf(&b, "\n[alpine]\nbranch = \"latest-stable\"\nrepositories = [\"main\", \"community\"]\npackages = %s\n", list(packages))
	if w.kind == forPi {
		b.WriteString("\n[kernel]\nflavour = \"rpi\"\n")
	}
	if w.kind == forContainer {
		b.WriteString("\n[container]\ncmd = [\"/bin/sh\"]\n")
	} else {
		fmt.Fprintf(&b, "\n[boot]\nconsole_autologin = %t # a root shell for anyone at the screen\n", w.autologin)
		fmt.Fprintf(&b, "\n[system]\nphysical = %t\ngrow_root = true\n", w.kind != forVM)
	}
	if len(services) > 0 {
		fmt.Fprintf(&b, "\n[services]\ndefault = %s\n", list(services))
	}
	if w.ssid != "" {
		fmt.Fprintf(&b, "\n[network.wifi]\nssid = %q\npassphrase_file = %q\ncountry = %q\n", w.ssid, passphrase, w.country)
		files = append(files, newFile{passphrase, w.passphrase + "\n", 0o600})
	}
	if len(w.images) > 0 {
		fmt.Fprintf(&b, "\n[podman]\nimages = %s\n# kube = [\"web.yaml\"] # files to start them with, for podman kube play\n", list(w.images))
	}
	if w.key != "" {
		fmt.Fprintf(&b, `
[ssh]
enabled = true

[[users]]
name = %q
uid = 1000
groups = ["wheel"]
authorized_keys_files = [%q]

[[files]]
destination = "/etc/doas.d/wheel.conf"
content = "permit nopass :wheel\n" # users log in with keys and have no usable password
mode = "0400"
`, w.user, keys)
		files = append(files, newFile{keys, w.key, 0o644})
	}
	return append(files, newFile{name, b.String(), 0o644})
}

// list is a TOML array; no item holds a space.
func list(items []string) string {
	return strings.ReplaceAll(fmt.Sprintf("%q", items), `" "`, `", "`)
}
