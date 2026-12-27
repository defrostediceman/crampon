package config

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestLoadMinimal(t *testing.T) {
	cfg, err := Load(filepath.Join("..", "..", "examples", "minimal.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Image.Name != "alpine-minimal" || cfg.Kernel.Flavour != "virt" {
		t.Fatalf("unexpected config: %#v", cfg)
	}
	if !filepath.IsAbs(cfg.Image.OutputDir) {
		t.Fatalf("output path is not absolute: %s", cfg.Image.OutputDir)
	}
}

func TestUnknownFieldRejected(t *testing.T) {
	p := writeConfig(t, minimal+"\n[wat]\nnope = true\n")
	_, err := Load(p)
	if err == nil || err.Error() != "line 13: wat: unknown setting" {
		t.Fatalf("expected the setting and its line, got %v", err)
	}
}

func TestDecodeErrorsNameTheLineAndNoSecret(t *testing.T) {
	const wifi = "\n[network.wifi]\npassphrase = \"hunter22\"\n"
	for body, want := range map[string]string{
		minimal + wifi:                                 "line 14: network.wifi.passphrase: unknown setting",
		minimal + "a = 1\nb = 2\n":                     "line 12: services.a: unknown setting\nline 13: services.b: unknown setting",
		minimal + "\n[ssh2]\nport = x\n" + wifi:        "line 14: unexpected character U+0078 'x' at start of value",
		strings.Replace(minimal, "\"v3.25\"", "3", 1):  "line 5: alpine.branch: cannot decode TOML integer",
		"extends = \"base.toml\"\n[image]\nname = x\n": "line 3: unexpected character",
	} {
		_, err := Load(writeConfig(t, body))
		if err == nil || !strings.HasPrefix(err.Error(), want) || strings.Contains(err.Error(), "hunter22") {
			t.Errorf("want %q, got %v", want, err)
		}
	}
	d := writeFiles(t, map[string]string{"image.toml": "extends = \"base.toml\"\n", "base.toml": minimal + wifi + "x = \n"})
	if _, err := Load(filepath.Join(d, "image.toml")); err == nil || !strings.HasPrefix(err.Error(), "base.toml: line 15: ") || strings.Contains(err.Error(), "hunter22") {
		t.Errorf("an error in an extended file: %v", err)
	}
}

func TestMissingConfigurationNamesTheWizard(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "image.toml")); err == nil || !strings.HasSuffix(err.Error(), "image.toml does not exist; crampon new makes one") {
		t.Fatal(err)
	}
}

func TestMessagesSayWhatToWrite(t *testing.T) {
	for want, body := range map[string]string{
		"use name or name=1.2.3-r0":                           strings.Replace(minimal, "[alpine]", "[alpine]\npackages = [\"curl>=8\"]", 1),
		"testing needs alpine.branch = \"edge\"":              strings.Replace(minimal, "[alpine]", "[alpine]\nrepositories = [\"main\", \"testing\"]", 1),
		"users[0].name: must be letters":                      minimal + "\n[[users]]\nname = \"root\"\nuid = 1000\n",
		"system.hostname: must be letters":                    strings.Replace(minimal, `"test"`, `"my_image.v2"`, 1),
		"(it is image.name unless set)":                       strings.Replace(minimal, `"test"`, `"my_image.v2"`, 1),
		"image.name: must be letters, digits and":             strings.Replace(minimal, `"test"`, `"my image"`, 1),
		"grow_root: add \"community\" to alpine.repositories": strings.Replace(minimal, "[system]", "[system]\ngrow_root = true", 1),
		"requires a non-root user with an authorised key":     strings.Replace(minimal, "[ssh]", "[ssh]\nenabled = true", 1),
		"path \"/etc/ssh/sshd_config\" is managed":            minimal + "\n[[files]]\ncontent = \"x\"\ndestination = \"/etc/ssh/sshd_config\"\n",
	} {
		if _, err := Load(writeConfig(t, body)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q, got %v", want, err)
		}
	}
}

// A private key would be given away with the image, even after a public one.
func TestPrivateKeyRefused(t *testing.T) {
	p := writeConfig(t, minimal+"\n[[users]]\nname = \"ada\"\nuid = 1000\nauthorized_keys_files = [\"keys\"]\n")
	const public = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAABAgMEBQYHCAkKCwwNDg8QERITFBUWFxgZGhscHR4f a@b\n"
	for keys, refused := range map[string]bool{public: false, public + "-----BEGIN OPENSSH PRIVATE KEY-----\n": true} {
		if err := os.WriteFile(filepath.Join(filepath.Dir(p), "keys"), []byte(keys), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(p); (err != nil) != refused || refused && !strings.Contains(err.Error(), "no private key") {
			t.Errorf("%q: %v", keys, err)
		}
	}
}

func TestDirectorySource(t *testing.T) {
	load := func(entry string, prepare func(dir string) error) (*Config, error) {
		p := writeConfig(t, minimal+"\n[[files]]\ncontent = \"x\"\ndestination = \"/opt/first\"\n[[files]]\n"+entry)
		dir := filepath.Join(filepath.Dir(p), "rootfs")
		if err := os.MkdirAll(filepath.Join(dir, "opt", "app"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := prepare(dir); err != nil {
			t.Fatal(err)
		}
		return Load(p)
	}
	write := func(name string, mode os.FileMode) func(string) error {
		return func(dir string) error { return os.WriteFile(filepath.Join(dir, name), []byte("x"), mode) }
	}
	const entry = "source = \"rootfs\"\ndestination = \"/\"\nuid = 7\ngid = 8\n"
	cfg, err := load(entry, func(dir string) error {
		return errors.Join(write("opt/app/run", 0o700)(dir), write("opt/config", 0o600)(dir))
	})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range cfg.Files[1:] {
		got = append(got, fmt.Sprint(*f.Source, " ", f.Destination, " ", f.Mode, " ", f.UID, " ", f.GID))
	}
	if want := []string{"rootfs/opt/app/run /opt/app/run 0755 7 8", "rootfs/opt/config /opt/config 0644 7 8"}; !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	for want, c := range map[string]struct {
		entry   string
		prepare func(string) error
	}{
		"files[1].mode: not for a directory":                      {entry + "mode = \"0600\"\n", write("a", 0o600)},
		"files[1].source: \"rootfs\" holds no files":              {entry, func(string) error { return nil }},
		"symlinks are not allowed":                                {entry, func(dir string) error { return os.Symlink("opt", filepath.Join(dir, "link")) }},
		"must be a regular file":                                  {entry, func(dir string) error { return syscall.Mkfifo(filepath.Join(dir, "pipe"), 0o600) }},
		"files[1].destination: path \"/etc/hostname\" is managed": {strings.Replace(entry, "\"/\"", "\"/etc\"", 1), write("hostname", 0o600)},
		"outside the configuration's directory":                   {strings.Replace(entry, "rootfs", "..", 1), write("a", 0o600)},
		"\"\": must be a regular file":                            {strings.Replace(entry, "rootfs", "", 1), write("a", 0o600)},
	} {
		if _, err := load(c.entry, c.prepare); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q, got %v", want, err)
		}
	}
}

func TestSummaryNotesKeysWithoutSSH(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		cfg := &Config{Users: []User{{Name: "a", AuthorizedKeysFiles: []string{"a.pub"}}}, SSH: SSH{Enabled: enabled}}
		var b strings.Builder
		WriteSummary(&b, cfg)
		if strings.Contains(b.String(), "ssh.enabled is not set") == enabled {
			t.Errorf("enabled %v: %s", enabled, b.String())
		}
	}
}

func TestSourceCannotEscape(t *testing.T) {
	d := t.TempDir()
	outside := filepath.Join(filepath.Dir(d), "outside")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(outside) })
	p := filepath.Join(d, "image.toml")
	body := minimal + "\n[[files]]\nsource = \"../outside\"\ndestination = \"/opt/x\"\n"
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(p)
	if err == nil || !strings.Contains(err.Error(), "copy it there") {
		t.Fatalf("expected escape error, got %v", err)
	}
}

func TestSourceSymlinkRejected(t *testing.T) {
	d := t.TempDir()
	target := filepath.Join(d, "target")
	if err := os.WriteFile(target, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("target", filepath.Join(d, "link")); err != nil {
		t.Fatal(err)
	}
	body := minimal + "\n[[files]]\nsource = \"link\"\ndestination = \"/opt/x\"\n"
	p := filepath.Join(d, "image.toml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(p)
	if err == nil || !strings.Contains(err.Error(), "symlinks are not allowed") {
		t.Fatalf("expected symlink error, got %v", err)
	}
}

func TestSourceCannotEscapeThroughSymlinkedDirectory(t *testing.T) {
	d, outside := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(d, "assets")); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(d, "image.toml")
	body := minimal + "\n[[files]]\nsource = \"assets/secret\"\ndestination = \"/opt/x\"\n"
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(p); err == nil {
		t.Fatal("source reached through an escaping symlinked directory was accepted")
	}
}

func TestSymlinkedDirectoryInsideConfigAccepted(t *testing.T) {
	d := t.TempDir()
	if err := os.Mkdir(filepath.Join(d, "real"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, "real", "motd"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	links := map[string]string{
		"relative": "real",
		"absolute": filepath.Join(d, "real"),
		"dotdot":   filepath.Join("..", filepath.Base(d), "real"),
	}
	for name, target := range links {
		if err := os.Symlink(target, filepath.Join(d, name)); err != nil {
			t.Fatal(err)
		}
		f, err := OpenInput(d, filepath.Join(name, "motd"))
		if err != nil {
			t.Errorf("%s symlink: %v", name, err)
			continue
		}
		_ = f.Close()
	}
}

func TestFIFOInputRejected(t *testing.T) {
	d := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(d, "pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenInput(d, "pipe"); err == nil || !strings.Contains(err.Error(), "regular file") {
		t.Fatalf("expected a regular-file error, got %v", err)
	}
}

func TestNonKernelLinuxPackagesAccepted(t *testing.T) {
	body := strings.Replace(minimal, `branch = "v3.25"`, "branch = \"v3.25\"\npackages = [\"linux-firmware-none\", \"linux-pam\"]", 1)
	cfg, err := Load(writeConfig(t, body))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.SourceSHA256) != 64 {
		t.Fatalf("configuration digest not recorded: %q", cfg.SourceSHA256)
	}
}

func TestNetworkMACIsCanonical(t *testing.T) {
	body := strings.Replace(minimal, "[network]", "[network]\nmac = \"52-54-00-AB-CD-EF\"", 1)
	cfg, err := Load(writeConfig(t, body))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Network.MAC != "52:54:00:ab:cd:ef" {
		t.Fatalf("MAC = %q", cfg.Network.MAC)
	}
}

func TestInvalidConfigurations(t *testing.T) {
	tests := map[string]string{
		"point release":                   strings.Replace(minimal, `branch = "v3.25"`, `branch = "v3.25.1"`, 1),
		"stable testing":                  strings.Replace(minimal, `branch = "v3.25"`, "branch = \"v3.25\"\nrepositories = [\"main\", \"testing\"]", 1),
		"bios":                            strings.Replace(minimal, "[boot]", "[boot]\nmode = \"bios\"", 1),
		"oci with a serial console":       strings.Replace(strings.Replace(minimal, `name = "test"`, "name = \"test\"\nformat = \"oci\"", 1), "[boot]", "[boot]\nserial_console = true", 1),
		"oci importing credentials":       strings.Replace(strings.Replace(minimal, `name = "test"`, "name = \"test\"\nformat = \"oci\"", 1), "[system]", "[system]\nimport_credentials = true", 1),
		"container without oci":           minimal + "\n[container]\ntag = \"x\"\n",
		"oci bad env":                     strings.Replace(minimal, `name = "test"`, "name = \"test\"\nformat = \"oci\"", 1) + "\n[container]\nenv = [\"no equals\"]\n",
		"oci uppercase name":              strings.Replace(minimal, `name = "test"`, "name = \"Test\"\nformat = \"oci\"", 1),
		"uki with grow_root":              strings.Replace(strings.Replace(minimal, `name = "test"`, "name = \"test\"\nformat = \"uki\"", 1), "[system]", "[system]\ngrow_root = true", 1),
		"uki with grub":                   strings.Replace(strings.Replace(minimal, `name = "test"`, "name = \"test\"\nformat = \"uki\"", 1), "[boot]", "[boot]\nloader = \"grub\"", 1),
		"uki with its own init":           strings.Replace(minimal, `name = "test"`, "name = \"test\"\nformat = \"uki\"", 1) + "\n[[files]]\ncontent = \"x\"\ndestination = \"/init\"\n",
		"secure boot with grub":           strings.Replace(minimal, "[boot]", "[boot]\nsecure_boot = { key = \"db.key\", certificate = \"db.crt\" }", 1),
		"secure boot without a key":       strings.Replace(minimal, "[boot]", "[boot]\nloader = \"uki\"\nsecure_boot = { certificate = \"db.crt\" }", 1),
		"managed uki hook file":           strings.Replace(minimal, "[boot]", "[boot]\nloader = \"uki\"", 1) + "\n[[files]]\ncontent = \"x\"\ndestination = \"/etc/uefi-keys/db.key\"\n",
		"physical container":              strings.Replace(strings.Replace(minimal, `name = "test"`, "name = \"test\"\nformat = \"oci\"", 1), "[system]", "[system]\nphysical = true", 1),
		"disk without a boot loader":      strings.Replace(minimal, "[boot]", "[boot]\nloader = \"none\"", 1),
		"control character in output_dir": strings.Replace(minimal, `name = "test"`, "name = \"test\"\noutput_dir = \"out\\nx\"", 1),
		"unsupported arch":                strings.Replace(minimal, `name = "test"`, "name = \"test\"\narch = \"riscv64\"", 1),
		"malformed package":               strings.Replace(minimal, `branch = "v3.25"`, "branch = \"v3.25\"\npackages = [\"--root\"]", 1),
		"reserved destination":            minimal + "\n[[files]]\ncontent = \"x\"\ndestination = \"/boot/x\"\n",
		"missing content":                 minimal + "\n[[files]]\ndestination = \"/opt/x\"\n",
		"kernel package":                  strings.Replace(minimal, `branch = "v3.25"`, "branch = \"v3.25\"\npackages = [\"linux-lts\"]", 1),
		"edge kernel package":             strings.Replace(minimal, `branch = "v3.25"`, "branch = \"v3.25\"\npackages = [\"linux-edge\"]", 1),
		"unaligned size":                  strings.Replace(minimal, `name = "test"`, "name = \"test\"\nsize = \"1073742335\"", 1),
		"local timezone":                  strings.Replace(minimal, "[system]", "[system]\ntimezone = \"Local\"", 1),
		"relative home":                   minimal + "\n[[users]]\nname = \"a\"\nuid = 1000\nhome = \"home/a\"\n",
		"malformed group":                 minimal + "\n[[users]]\nname = \"a\"\nuid = 1000\ngroups = [\"no such group\"]\n",
		"low gid":                         minimal + "\n[[users]]\nname = \"a\"\nuid = 1000\ngid = 100\n",
		"uid beyond mapping":              minimal + "\n[[users]]\nname = \"a\"\nuid = 70000\n",
		"file owner too high":             minimal + "\n[[files]]\ncontent = \"x\"\ndestination = \"/opt/x\"\nuid = 70000\n",
		"negative file owner":             minimal + "\n[[files]]\ncontent = \"x\"\ndestination = \"/opt/x\"\nuid = -5\n",
		"managed grub file":               minimal + "\n[[files]]\ncontent = \"x\"\ndestination = \"/etc/default/grub\"\n",
		"ancestor of managed":             minimal + "\n[[files]]\ncontent = \"x\"\ndestination = \"/usr/libexec\"\n",
		"replaces a home":                 minimal + "\n[[users]]\nname = \"svc\"\nuid = 1000\n[[files]]\ncontent = \"x\"\ndestination = \"/home/svc\"\n",
		"nested destinations":             minimal + "\n[[files]]\ncontent = \"x\"\ndestination = \"/opt/a\"\n[[files]]\ncontent = \"x\"\ndestination = \"/opt/a/b\"\n",
		"unknown cloud init":              minimal + "\n[cloud]\ninit = \"ignition\"\n",
		"cloud-init without community":    minimal + "\n[cloud]\ninit = \"cloud-init\"\n",
		"unknown tiny-cloud provider":     minimal + "\n[cloud]\ninit = \"tiny-cloud\"\nproviders = [\"ibm\"]\n",
		"providers without tiny-cloud":    strings.Replace(minimal, "branch = \"v3.25\"", "branch = \"v3.25\"\nrepositories = [\"main\", \"community\"]", 1) + "\n[cloud]\ninit = \"cloud-init\"\nproviders = [\"aws\"]\n",
		"virtio console without virt":     strings.Replace(strings.Replace(minimal, "[boot]", "[boot]\nvirtio_console = true", 1), "[kernel]", "[kernel]\nflavour = \"lts\"", 1),
		"malformed network MAC":           strings.Replace(minimal, "[network]", "[network]\nmac = \"not-a-mac\"", 1),
		"64-bit network MAC":              strings.Replace(minimal, "[network]", "[network]\nmac = \"52:54:00:12:34:56:78:90\"", 1),
		"network MAC without networking":  strings.Replace(minimal, "[network]", "[network]\nmode = \"none\"\nmac = \"52:54:00:12:34:56\"", 1),
		"long network interface":          strings.Replace(minimal, "[network]", "[network]\ninterface = \"interface-too-long\"", 1),
	}
	for name, body := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := Load(writeConfig(t, body)); err == nil {
				t.Fatal("invalid configuration succeeded")
			}
		})
	}
}

func TestStaticNetwork(t *testing.T) {
	const v4, v6 = "address = \"192.0.2.2/24\"\n", "address6 = \"2001:db8::2/64\"\n"
	for network, want := range map[string]string{
		"mode = \"static\"\n" + v4: "",
		"mode = \"static\"\n" + v6 + "gateway6 = \"fe80::1\"\ndns = [\"2001:db8::53\", \"192.0.2.53\"]\n": "",
		"mode = \"static\"\n" + v4 + v6:                     "",
		"mode = \"dhcp\"\n" + v6:                            "",
		"mode = \"static\"\n":                               "network.address:",
		"mode = \"static\"\ngateway = \"192.0.2.1\"\n" + v6: "network.address:",
		"mode = \"static\"\naddress = \"2001:db8::2/64\"\n": "network.address:",
		"mode = \"static\"\ndns = [\"example.org\"]\n" + v4: "network.dns:",
		"mode = \"none\"\n" + v6:                            "not allowed with none",
		"address6 = \"192.0.2.2/24\"\n":                     "network.address6:",
		"address6 = \"2001:db8::2\"\n":                      "network.address6:",
		"gateway6 = \"fe80::1\"\n":                          "network.address6:",
		"address6 = \"ff02::5/64\"\n":                       "network.address6:",
		"gateway6 = \"::\"\n" + v6:                          "network.gateway6:",
		"gateway6 = \"192.0.2.1\"\n" + v6:                   "network.gateway6:",
	} {
		_, err := Load(writeConfig(t, strings.Replace(minimal, "[network]\n", "[network]\n"+network, 1)))
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%q: got %v", network, err)
		}
	}
}

func TestExtraRepositories(t *testing.T) {
	const key = "-----BEGIN PUBLIC KEY-----\nMCowBQYDK2VwAyEAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=\n-----END PUBLIC KEY-----\n"
	load := func(repositories ...[2]string) error {
		body := minimal
		for _, r := range repositories {
			body += "\n[[alpine.extra_repositories]]\nurl = \"" + r[0] + "\"\nkey_file = \"" + r[1] + "\"\n"
		}
		p := writeConfig(t, body)
		for name, content := range map[string]string{
			"a.pub": key, "other/a.pub": key, "two.pub": key + key,
			"private": strings.ReplaceAll(key, "PUBLIC", "PRIVATE"),
		} {
			name = filepath.Join(filepath.Dir(p), name)
			if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		_, err := Load(p)
		return err
	}
	const url = "https://example.org/v3.25/main"
	if err := load([2]string{url, "a.pub"}, [2]string{url + "2", "a.pub"}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range [][3]string{
		{"http://example.org", "a.pub", "[1].url"},
		{"https://me:secret@example.org", "a.pub", "[1].url"},
		{"https://example.org/a b", "a.pub", "[1].url"},
		{url, "a.pub", "repeated"},
		{url + "2", "none.pub", "[1].key_file"},
		{url + "2", "private", "one PEM public key"},
		{url + "2", "two.pub", "one PEM public key"},
		{url + "2", "other/a.pub", "another key"},
	} {
		if err := load([2]string{url, "a.pub"}, [2]string{tc[0], tc[1]}); err == nil || !strings.Contains(err.Error(), tc[2]) || strings.Contains(err.Error(), "secret") {
			t.Errorf("%v: got %v", tc, err)
		}
	}
}

func TestPodman(t *testing.T) {
	const image = "docker.io/library/busybox:1.37"
	load := func(format, images, kube string) (*Config, error) {
		body := strings.Replace(minimal, "[alpine]", "[alpine]\nrepositories = [\"main\", \"community\"]", 1)
		p := writeConfig(t, strings.Replace(body, "[image]", "[image]\nformat = \""+format+"\"", 1)+"\n[podman]\nimages = ["+images+"]\nkube = [\""+kube+"\"]\n")
		if err := os.WriteFile(filepath.Join(filepath.Dir(p), "web.yaml"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		return Load(p)
	}
	if _, err := load("raw", `"`+image+`", "`+image+"@sha256:"+strings.Repeat("a", 64)+`"`, "web.yaml"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range [][4]string{
		{"raw", `"busybox"`, "web.yaml", "not a full name"},
		{"raw", `"` + image + `", "` + image + `"`, "web.yaml", "repeated"},
		{"raw", `"` + image + `"`, "none.yaml", "podman.kube[0]"},
		{"uki", `"` + image + `"`, "web.yaml", "only for disk images"},
	} {
		if _, err := load(tc[0], tc[1], tc[2]); err == nil || !strings.Contains(err.Error(), tc[3]) {
			t.Errorf("%v: got %v", tc, err)
		}
	}
}

func TestWiFi(t *testing.T) {
	const wifi = "\n[network.wifi]\nssid = \"a \\\"b\\\" # c\"\npassphrase_file = \"wifi\"\ncountry = \"GB\"\n"
	load := func(body, passphrase string) (*Config, error) {
		p := writeConfig(t, strings.Replace(minimal, "[kernel]", "[kernel]\nflavour = \"lts\"", 1)+body)
		if err := os.WriteFile(filepath.Join(filepath.Dir(p), "wifi"), []byte(passphrase), 0o600); err != nil {
			t.Fatal(err)
		}
		return Load(p)
	}
	cfg, err := load(wifi, "correct horse\n")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Network.Interface != "wlan0" || !slices.Contains(cfg.EffectivePackages(), "wpa_supplicant") {
		t.Errorf("interface %q, packages %q", cfg.Network.Interface, cfg.EffectivePackages())
	}
	for name, c := range map[string]struct{ body, passphrase, want string }{
		"country":    {strings.Replace(wifi, "GB", "gb", 1), "correct horse", "country"},
		"ssid":       {strings.Replace(wifi, "a ", `a\n`, 1), "correct horse", "wifi.ssid"},
		"cloud-init": {wifi + "[cloud]\ninit = \"tiny-cloud\"\n", "correct horse", "cloud.init"},
		"file":       {wifi + "[[files]]\ndestination = \"/etc/conf.d/wpa_supplicant\"\ncontent = \"\"\n", "correct horse", "written from network.wifi"},
		"not a file": {strings.Replace(wifi, "= \"wifi\"", "= \"correct horse\"", 1), "correct horse", "no such file"},
		"short":      {wifi, "secret", "8 to 63"},
		"two lines":  {wifi, "correct horse\nbattery staple\n", "8 to 63"},
	} {
		_, err := load(c.body, c.passphrase)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v", name, err)
		} else if strings.Contains(err.Error(), c.passphrase) {
			t.Errorf("%s: the error holds the passphrase", name)
		}
	}
}

func TestParseSize(t *testing.T) {
	for in, want := range map[string]uint64{"1GiB": 1 << 30, "512MiB": 512 << 20, "42": 42} {
		got, err := ParseSize(in)
		if err != nil || got != want {
			t.Errorf("ParseSize(%q)=(%d,%v), want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"0", "-1GiB", "1GB", "18446744073709551615GiB"} {
		if _, err := ParseSize(in); err == nil {
			t.Errorf("ParseSize(%q) succeeded", in)
		}
	}
}

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "image.toml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

const minimal = `schema_version = 1
[image]
name = "test"
[alpine]
branch = "v3.25"
[kernel]
[boot]
[system]
[network]
[ssh]
[services]
`

func TestConsoles(t *testing.T) {
	for arch, port := range map[string]string{"x86_64": "ttyS0", "aarch64": "ttyAMA0"} {
		data := strings.Replace(minimal, `name = "test"`, "name = \"test\"\narch = \""+arch+"\"", 1)
		cfg, err := Load(writeConfig(t, data))
		if err != nil {
			t.Fatal(err)
		}
		if got := cfg.Consoles(); len(got) != 2 || got[0] != port || got[1] != "hvc0" || !strings.HasSuffix(cfg.KernelArgs(), " console="+port+",115200 console=hvc0") {
			t.Fatalf("%s: consoles %q, args %q", arch, got, cfg.KernelArgs())
		}
		lts, err := Load(writeConfig(t, strings.Replace(data, "[kernel]", "[kernel]\nflavour = \"lts\"", 1)))
		if err != nil {
			t.Fatal(err)
		}
		if got := lts.Consoles(); len(got) != 1 || got[0] != port {
			t.Fatalf("%s lts: consoles %q", arch, got)
		}
		off, err := Load(writeConfig(t, strings.Replace(data, "[boot]", "[boot]\nserial_console = false\nvirtio_console = false", 1)))
		if err != nil {
			t.Fatal(err)
		}
		if len(off.Consoles()) != 0 || strings.Contains(off.KernelArgs(), "console=") {
			t.Fatalf("%s: consoles disabled but %q, args %q", arch, off.Consoles(), off.KernelArgs())
		}
	}
	oci, err := Load(writeConfig(t, strings.Replace(minimal, `name = "test"`, "name = \"test\"\nformat = \"oci\"", 1)))
	if err != nil {
		t.Fatal(err)
	}
	if len(oci.Consoles()) != 0 {
		t.Fatalf("oci: consoles %q", oci.Consoles())
	}
}

func TestImportCredentialsDefault(t *testing.T) {
	disk, err := Load(writeConfig(t, minimal))
	if err != nil {
		t.Fatal(err)
	}
	oci, err := Load(writeConfig(t, strings.Replace(minimal, `name = "test"`, "name = \"test\"\nformat = \"oci\"", 1)))
	if err != nil {
		t.Fatal(err)
	}
	off, err := Load(writeConfig(t, strings.Replace(minimal, "[system]", "[system]\nimport_credentials = false", 1)))
	if err != nil {
		t.Fatal(err)
	}
	if !disk.ImportsCredentials() || oci.ImportsCredentials() || off.ImportsCredentials() {
		t.Fatalf("disk %v, oci %v, off %v", disk.ImportsCredentials(), oci.ImportsCredentials(), off.ImportsCredentials())
	}
}

func TestUKI(t *testing.T) {
	cfg, err := Load(writeConfig(t, strings.Replace(minimal, `name = "test"`, "name = \"test\"\nformat = \"uki\"", 1)))
	if err != nil {
		t.Fatal(err)
	}
	// A machine like a disk image, but with no disk: no root= or initramfs
	// modules on the kernel command line, and no boot loader.
	if !cfg.IsUKI() || cfg.IsContainer() || cfg.HasDisk() || !cfg.ImportsCredentials() || cfg.Boot.Loader != "none" {
		t.Fatalf("uki %v, container %v, disk %v, credentials %v, loader %q", cfg.IsUKI(), cfg.IsContainer(), cfg.HasDisk(), cfg.ImportsCredentials(), cfg.Boot.Loader)
	}
	if got := cfg.KernelArgs(); got != "console=ttyS0,115200 console=hvc0" {
		t.Fatalf("kernel arguments %q", got)
	}
	if got := cfg.EffectivePackages(); len(got) != 0 {
		t.Fatalf("packages %q", got)
	}
	disk, err := Load(writeConfig(t, minimal))
	if err != nil {
		t.Fatal(err)
	}
	if !disk.HasDisk() || disk.Boot.Loader != "grub" || !strings.HasPrefix(disk.KernelArgs(), "rootfstype=ext4 modules=nvme,scsi,virtio console=") {
		t.Fatalf("disk %v, loader %q, args %q", disk.HasDisk(), disk.Boot.Loader, disk.KernelArgs())
	}
}

// writeKeyPair writes a PEM key and its self-signed certificate.
func writeKeyPair(t *testing.T, dir, name string, key crypto.Signer) {
	t.Helper()
	template := &x509.Certificate{SerialNumber: big.NewInt(1), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	for file, block := range map[string]*pem.Block{name + ".crt": {Type: "CERTIFICATE", Bytes: der}, name + ".key": {Type: "PRIVATE KEY", Bytes: pkcs8}} {
		if err := os.WriteFile(filepath.Join(dir, file), pem.EncodeToMemory(block), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestISO(t *testing.T) {
	const iso = "schema_version = 1\n[image]\nname = \"test\"\nformat = \"iso\"\n[alpine]\nbranch = \"v3.25\"\nrepositories = [\"main\", \"community\"]\n"
	c, err := Load(writeConfig(t, iso+"[system]\nphysical = true\n[boot]\npersistence = true\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.HasDisk() || c.Kernel.Flavour != "lts" || !slices.Contains(c.Kernel.InitramfsFeatures, "usb") {
		t.Fatalf("unexpected configuration: %+v", c)
	}
	if args := c.KernelArgs(); strings.Contains(args, "rootfstype") {
		t.Fatalf("the command line names a root file system: %s", args)
	}
	for body, want := range map[string]string{
		"[system]\ngrow_root = true\n":                       "system.grow_root: image.format",
		"[boot]\nloader = \"uki\"\n":                         "boot.loader: must be grub",
		"[podman]\nimages = [\"example.org/a:1\"]\n":         "podman: only for disk images",
		"[kernel]\nflavour = \"rpi\"\n":                      "needs a disk image",
		"[boot.secure_boot]\nkey = \"a\"\ncertificate=\"b\"": "boot.secure_boot: needs",
	} {
		if _, err := Load(writeConfig(t, iso+body)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v, want %q", body, err, want)
		}
	}
	if _, err := Load(writeConfig(t, strings.Replace(iso, "iso", "qcow2", 1)+"[boot]\npersistence = true\n")); err == nil || !strings.Contains(err.Error(), "boot.persistence: needs") {
		t.Errorf("persistence on a disk: %v", err)
	}
}

func TestSecureBoot(t *testing.T) {
	good, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	other, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	ec, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	load := func(key, certificate string) (*Config, error) {
		path := writeConfig(t, strings.Replace(minimal, "[boot]", "[boot]\nloader = \"uki\"\nsecure_boot = { key = \""+key+"\", certificate = \""+certificate+"\" }", 1))
		writeKeyPair(t, filepath.Dir(path), "good", good)
		writeKeyPair(t, filepath.Dir(path), "other", other)
		writeKeyPair(t, filepath.Dir(path), "ec", ec)
		var both [2]string
		for i, name := range []string{"good.key", "good.crt"} {
			data, err := os.ReadFile(filepath.Join(filepath.Dir(path), name))
			if err != nil {
				t.Fatal(err)
			}
			both[i] = string(data)
		}
		for name, data := range map[string]string{"key-first.pem": both[0] + both[1], "key-last.pem": both[1] + both[0], "commented.pem": "text\n" + both[1]} {
			if err := os.WriteFile(filepath.Join(filepath.Dir(path), name), []byte(data), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return Load(path)
	}
	cfg, err := load("good.key", "good.crt")
	if err != nil {
		t.Fatal(err)
	}
	if s := cfg.Summary(); !cfg.BootsUKI() || !cfg.Signed() || !s.SecureBoot || s.Boot != "uefi/uki" {
		t.Fatalf("boots a UKI %v, signed %v, summary %+v", cfg.BootsUKI(), cfg.Signed(), s)
	}
	if got := cfg.EffectivePackages(); !slices.Equal(got, []string{"secureboot-hook", "systemd-efistub"}) {
		t.Fatalf("packages %q", got)
	}
	for _, pair := range [][2]string{{"other.key", "good.crt"}, {"ec.key", "ec.crt"}, {"good.crt", "good.crt"}, {"missing.key", "good.crt"}, {"good.key", "key-first.pem"}, {"good.key", "key-last.pem"}, {"good.key", "commented.pem"}} {
		if _, err := load(pair[0], pair[1]); err == nil || !strings.Contains(err.Error(), "boot.secure_boot") {
			t.Errorf("key %s with certificate %s: %v", pair[0], pair[1], err)
		}
	}
}

func TestPhysical(t *testing.T) {
	physical := strings.Replace(minimal, "[system]", "[system]\nphysical = true", 1)
	cfg, err := Load(writeConfig(t, physical))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Kernel.Flavour != "lts" || cfg.Image.Size != "4GiB" || cfg.Image.Format != "raw" || cfg.ImportsCredentials() || len(cfg.Consoles()) != 0 {
		t.Fatalf("kernel %s, size %s, format %s, credentials %v, consoles %q", cfg.Kernel.Flavour, cfg.Image.Size, cfg.Image.Format, cfg.ImportsCredentials(), cfg.Consoles())
	}
	if got := cfg.KernelArgs(); !strings.HasSuffix(got, " console=tty0") {
		t.Fatalf("kernel arguments %q", got)
	}
	if got := cfg.EffectivePackages(); !slices.Contains(got, "linux-firmware") {
		t.Fatalf("packages %q", got)
	}
	// chosen firmware replaces all of it, and autologin covers the screen
	cfg, err = Load(writeConfig(t, strings.Replace(strings.Replace(physical, `branch = "v3.25"`, "branch = \"v3.25\"\npackages = [\"linux-firmware-intel\"]", 1), "[boot]", "[boot]\nconsole_autologin = true", 1)))
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.EffectivePackages(); slices.Contains(got, "linux-firmware") {
		t.Fatalf("packages %q", got)
	}
	if got := cfg.Consoles(); !slices.Equal(got, []string{"tty1"}) || strings.Contains(cfg.KernelArgs(), "tty1") {
		t.Fatalf("consoles %q, kernel arguments %q", got, cfg.KernelArgs())
	}
}

func TestRaspberryPi(t *testing.T) {
	pi := strings.Replace(minimal, "[kernel]", "[kernel]\nflavour = \"rpi\"", 1)
	cfg, err := Load(writeConfig(t, pi))
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.EffectivePackages(); !slices.Contains(got, "u-boot-raspberrypi") || !slices.Contains(got, "raspberrypi-bootloader") || slices.Contains(got, "linux-firmware") {
		t.Fatalf("packages %q", got)
	}
	if got := cfg.KernelArgs(); !strings.HasSuffix(got, " 8250.nr_uarts=1 console=tty0") {
		t.Fatalf("kernel arguments %q", got)
	}
	if cfg.Image.Size != "2GiB" || cfg.Image.Arch != "aarch64" || cfg.Image.Format != "raw" || !cfg.System.Physical {
		t.Fatalf("image %+v, system %+v", cfg.Image, cfg.System)
	}
	for want, body := range map[string]string{
		"image.arch":          strings.Replace(pi, "[image]", "[image]\narch = \"x86_64\"", 1),
		"image.size":          strings.Replace(pi, "[image]", "[image]\nsize = \"2049GiB\"", 1),
		"boot.serial_console": strings.Replace(pi, "[boot]", "[boot]\nserial_console = true", 1),
		"boot.secure_boot":    strings.Replace(pi, "[boot]", "[boot]\nloader = \"uki\"\nsecure_boot = { key = \"db.key\", certificate = \"db.crt\" }", 1),
	} {
		if _, err := Load(writeConfig(t, body)); err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "rpi") {
			t.Errorf("%s: %v", want, err)
		}
	}
}
