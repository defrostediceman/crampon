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

func TestResolvConfNamesTheInterfaceOfALinkLocalServer(t *testing.T) {
	c := &config.Config{Network: config.Network{Mode: "static", Interface: "eth0", DNS: []string{"192.0.2.53", "2001:db8::53", "fe80::1"}}}
	if got, want := renderResolvConf(c), "nameserver 192.0.2.53\nnameserver 2001:db8::53\nnameserver fe80::1%eth0\n"; !strings.Contains(got, want) {
		t.Errorf("got %s", got)
	}
}

func TestPrepareExtraRepositories(t *testing.T) {
	cfg, err := config.Load(filepath.Join("..", "..", "tests", "integration", "full.toml"))
	if err != nil {
		t.Fatal(err)
	}
	second := cfg.Alpine.Extra[0]
	second.URL += "line"
	cfg.Alpine.Extra = append(cfg.Alpine.Extra, second) // with the same key
	got, err := Prepare(t.TempDir(), cfg, "v3.25")
	if err != nil {
		t.Fatal(err)
	}
	repos, _ := os.ReadFile(got.Repositories)
	if !strings.HasSuffix(string(repos), "/v3.25/community\n"+cfg.Alpine.Extra[0].URL+"\n"+second.URL+"\n") {
		t.Errorf("repositories: %s", repos)
	}
	if keys, _ := os.ReadDir(got.KeysDir); len(keys) != 1 || keys[0].Name() != "nginx_signing.rsa.pub" {
		t.Errorf("keys: %v", keys)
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
	cfg := &config.Config{Hooks: config.Hooks{Build: []string{"a.sh", "it's b.sh"}, TimeoutSeconds: 30}}
	script := renderGuestScript(cfg)
	if !strings.Contains(script, "timeout -k 5 30 /bin/sh /mnt/build-001.sh || { echo 'Crampon: build hook it'\\''s b.sh failed or timed out'") {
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

func TestShellMustBeInTheImage(t *testing.T) {
	cfg := &config.Config{Hooks: config.Hooks{Build: []string{"a.sh"}}, Users: []config.User{{Name: "a", Shell: "/bin/ash"}, {Name: "b", Shell: "/bin/bash"}}}
	script := renderGuestScript(cfg)
	check := strings.Index(script, "[ -x '/bin/bash' ] || { echo 'Crampon: users[1].shell: /bin/bash is not in the image; add its package' >&2; exit 1; }\n")
	if hook := strings.Index(script, "/mnt/build-000.sh"); check < hook {
		t.Fatalf("no check after the build hooks, which may install a shell:\n%s", script)
	}
}

func TestNetworkNameService(t *testing.T) {
	dir := t.TempDir()
	for name, mac := range map[string]string{"eth0": "00:11:22:33:44:55", "eth1": "52:54:00:12:34:56"} {
		if err := os.MkdirAll(filepath.Join(dir, name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name, "address"), []byte(mac+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name, "flags"), []byte("0x1003\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cfg := &config.Config{Network: config.Network{Interface: "eth0", MAC: "52:54:00:12:34:56"}}
	service := strings.ReplaceAll(networkNameService(cfg), "/sys/class/net", dir)
	script := "ebegin() { :; }\neend() { return \"$1\"; }\nip() { echo \"$*\"; }\n" + strings.TrimPrefix(service, "#!/sbin/openrc-run\n") + "\nstart\n"
	out, err := exec.Command("sh", "-c", script).CombinedOutput()
	if err != nil {
		t.Fatalf("service failed: %v\n%s", err, out)
	}
	for _, want := range []string{"link set dev eth0 name crampon-old0", "link set dev eth1 name eth0"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	guest := renderGuestScript(cfg)
	if !strings.Contains(guest, `rc_need="${rc_need:+$rc_need }crampon-network-name"`) || !strings.Contains(guest, "rc-update add crampon-network-name boot") {
		t.Fatal("networking does not require the naming service")
	}
	rollback := "ebegin() { :; }\neend() { return \"$1\"; }\newarn() { :; }\nip() { echo \"$*\"; [ \"$*\" != \"link set dev eth1 name eth0\" ]; }\n" + strings.TrimPrefix(service, "#!/sbin/openrc-run\n") + "\nstart\n"
	out, err = exec.Command("sh", "-c", rollback).CombinedOutput()
	if err == nil {
		t.Fatal("injected rename failure succeeded")
	}
	for _, want := range []string{"link set dev eth1 up", "link set dev crampon-old0 name eth0", "link set dev eth0 up"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("rollback missing %q in:\n%s", want, out)
		}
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
	on := true
	cfg.System.ImportCredentials = &on
	if !strings.Contains(renderGuestScript(cfg), "Match User root\n\tPermitRootLogin prohibit-password\n\tAuthorizedKeysFile "+credentialsDir+"/ssh.authorized_keys.root "+credentialsDir+"/ssh.ephemeral-authorized_keys-all\n") {
		t.Fatal("import_credentials does not let root log in with the credential's keys")
	}
}

func TestTmpfilesExtra(t *testing.T) {
	dir := t.TempDir()
	p := func(name string) string { return filepath.Join(dir, name) }
	write := func(name, data string) {
		if err := os.WriteFile(p(name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("kept", "old")
	write("target", "target")
	if err := os.Symlink(p("target"), p("link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(p("dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	lines := []string{
		"f+~ " + p("new/sub/file") + " 0640 root root - aGVsbG8K",
		"f+ " + p("empty") + " 0600 root root -",
		"f+~ " + p("link") + " 0644 root root - eA==",
		"f~ " + p("kept") + " 0644 root root - bmV3",
		"d " + p("d") + " 0755 root root -",
		"f+ " + p("owned") + " 0644 nobody root -",
		"f+~ " + p("bad") + " 0644 root root - !!!",
		"f+ " + p("dir") + " 0644 root root -",
		"f+ " + p("slash") + "/ 0644 root root -",
		"f+ " + p("plain") + " 0755 root root - text with spaces",
	}
	// No final newline: the last line still counts.
	write("tmpfiles.extra", strings.Join(lines, "\n"))
	service := strings.TrimPrefix(credentialsService(&config.Config{}), "#!/sbin/openrc-run\n")
	script := "ewarn() { echo \"$*\"; }\nchown() { :; }\n" + service + "\numask 022\ntmpfiles " + p("tmpfiles.extra") + "\n"
	out, err := exec.Command("sh", "-c", script).CombinedOutput()
	if err != nil {
		t.Fatalf("tmpfiles failed: %v\n%s", err, out)
	}
	for _, want := range []string{"d is not supported", "owned: only root", "bad: not written", "dir: is a directory", "slash/: not a file path"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("no warning %q in:\n%s", want, out)
		}
	}
	check := func(name, content string, mode os.FileMode) {
		t.Helper()
		info, err := os.Lstat(p(name))
		if err != nil {
			t.Fatal(err)
		}
		got, _ := os.ReadFile(p(name))
		if !info.Mode().IsRegular() || info.Mode().Perm() != mode || string(got) != content {
			t.Errorf("%s: %v %q", name, info.Mode(), got)
		}
	}
	check("new/sub/file", "hello\n", 0o640)
	check("empty", "", 0o600)
	check("link", "x", 0o644)
	check("target", "target", 0o644)
	check("kept", "old", 0o644)
	check("plain", "text with spaces", 0o755)
	for _, name := range []string{"bad", "owned", "d", "slash"} {
		if _, err := os.Lstat(p(name)); err == nil {
			t.Errorf("%s was written", name)
		}
	}
	if leftovers, _ := filepath.Glob(p(".crampon-*")); len(leftovers) > 0 {
		t.Errorf("temporary files left: %v", leftovers)
	}
}

// The key pair goes into a disk that signs its own upgrades, and never into a
// UKI image.
func TestSigningKeyIsOnlyOnDisks(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"k", "c"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for format, inImage := range map[string]bool{"qcow2": true, "uki": false} {
		cfg, err := config.Load(filepath.Join("..", "..", "examples", "minimal.toml"))
		if err != nil {
			t.Fatal(err)
		}
		cfg.SourceDir, cfg.Image.Format, cfg.Boot.Loader = dir, format, "uki"
		cfg.Boot.SecureBoot = config.SecureBoot{Key: "k", Certificate: "c"}
		r, err := Prepare(t.TempDir(), cfg, "v3.25")
		if err != nil {
			t.Fatal(err)
		}
		if data, err := os.ReadFile(r.SigningKey); err != nil || string(data) != "k" {
			t.Fatalf("%s: signing key %q, %v", format, data, err)
		}
		if got := strings.HasPrefix(r.SigningKey, r.Skeleton+"/"); got != inImage {
			t.Errorf("%s: key in the image: %v", format, got)
		}
		script, err := os.ReadFile(r.GuestScript)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(string(script), "signing_disabled=no"); got != inImage {
			t.Errorf("%s: signing hook configured: %v", format, got)
		}
		if strings.Contains(string(script), "/etc/default/grub") {
			t.Errorf("%s: GRUB configured", format)
		}
	}
}

func TestWiFiPassphraseStaysOutOfTheManifest(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "wifi"), []byte("correct horse\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{SourceDir: dir}
	cfg.Network.WiFi = config.WiFi{SSID: "Home", PassphraseFile: "wifi", Country: "GB"}
	r, err := Prepare(t.TempDir(), cfg, "v3.25")
	if err != nil {
		t.Fatal(err)
	}
	conf, err := os.ReadFile(filepath.Join(r.Skeleton, "etc", "wpa_supplicant", "wpa_supplicant.conf"))
	if err != nil || !strings.Contains(string(conf), "\tssid=486f6d65\n") || !strings.Contains(string(conf), "\tsae_password=636f727265637420686f727365\n") {
		t.Fatalf("%v: %s", err, conf)
	}
	// The manifest publishes the inputs, and a passphrase's digest can be guessed.
	if len(r.Inputs) > 0 {
		t.Fatalf("inputs: %v", r.Inputs)
	}
}

func TestInstallListIsForImagesToInstall(t *testing.T) {
	content := "x"
	cfg := &config.Config{Files: []config.File{{Destination: "/usr/share/app/file", Content: &content}}, Users: []config.User{{Name: "bob", Home: "/data/bob"}}}
	if strings.Contains(renderGuestScript(cfg), "lbu.list") {
		t.Fatal("lbu.list in a virtual machine's image")
	}
	cfg.Image.Format = "iso"
	if !strings.Contains(renderGuestScript(cfg), "lbu.list") {
		t.Fatal("no lbu.list in a live ISO, which setup-disk can install")
	}
	cfg.Image.Format = ""
	cfg.System.Physical = true
	script := renderGuestScript(cfg)
	for _, want := range []string{"\n+etc/init.d\n", "\n+usr/share/app/file\n", "\n+data/bob\n", "\n-etc/ssh/ssh_host_*\n"} {
		if !strings.Contains(script, want) {
			t.Errorf("no %q in lbu.list", want)
		}
	}
}

func TestRaspberryPiBoot(t *testing.T) {
	cfg := &config.Config{}
	cfg.Kernel.Flavour = "lts"
	if strings.Contains(renderGuestScript(cfg), "u-boot") {
		t.Fatal("U-Boot in another machine's image")
	}
	cfg.Kernel.Flavour = "rpi"
	cfg.Hooks.Build = []string{"hook.sh"}
	script := renderGuestScript(cfg)
	boot, hook := strings.Index(script, "\nkernel=u-boot.bin\n"), strings.Index(script, "/mnt/build-000.sh")
	if boot < 0 || hook < boot {
		t.Fatalf("config.txt is not written before build hooks can change it: %d, %d", boot, hook)
	}
	if !strings.Contains(script, "rc-update add swclock boot") {
		t.Fatal("no swclock")
	}
	cfg.Services.Boot = []string{"hwclock"}
	if script := renderGuestScript(cfg); strings.Contains(script, "swclock") || strings.Contains(script, "del hwclock") {
		t.Fatal("the hardware clock asked for is turned off")
	}
}
