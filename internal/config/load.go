// Package config loads and validates Crampon's versioned TOML schema.
package config

import (
	"bytes"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/pelletier/go-toml/v2"
	"golang.org/x/crypto/ssh"
)

var (
	nameRE    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	hostRE    = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)
	packageRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9+_.-]*(?:=[A-Za-z0-9][A-Za-z0-9+_.~-]*-r[0-9]+)?$`)
	branchRE  = regexp.MustCompile(`^v[0-9]+\.[0-9]+$`)
	// Alpine's kernel packages; other linux-* packages (linux-firmware-*,
	// linux-pam, linux-headers) are ordinary packages.
	kernelPackageRE = regexp.MustCompile(`^linux-(virt|lts|stable|edge|rpi[0-9]*)$`)
	countryRE       = regexp.MustCompile(`^[A-Z]{2}$`)
	passphraseRE    = regexp.MustCompile(`^[ -~]{8,63}$`)
	versionRE       = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9+_.~-]*-r[0-9]+$`)
	reservedPaths   = []string{"/boot", "/dev", "/proc", "/run", "/sys", "/mnt", "/etc/apk", "/etc/passwd", "/etc/group", "/etc/shadow", "/etc/hostname", "/etc/network", "/etc/ssh", "/etc/localtime", "/etc/timezone", "/etc/alpine-release", "/etc/default/grub", "/etc/update-grub.conf", "/etc/init.d/crampon-first-boot", "/etc/init.d/crampon-growroot", "/etc/init.d/crampon-credentials", "/etc/init.d/crampon-network-name", "/etc/init.d/crampon-vsock-ssh", "/etc/init.d/crampon-podman", "/etc/init.d/crampon-wifi", "/etc/containers/kube", "/usr/libexec/crampon", "/var/lib/crampon"}
)

// HasPodman reports whether the image comes with containers.
func (c *Config) HasPodman() bool { return len(c.Podman.Images)+len(c.Podman.Kube) > 0 }

// HasWiFi reports whether the image joins a wireless network.
func (c *Config) HasWiFi() bool { return c.Network.WiFi != WiFi{} }

// DefaultMirror is the Alpine mirror used unless alpine.mirror names another.
const DefaultMirror = "https://dl-cdn.alpinelinux.org/alpine"

// ImageFormats are the image formats Crampon writes: qcow2 and raw for
// QEMU/KVM, vmdk for VMware, vhdx for Hyper-V, vhd (fixed size) for Azure, vdi
// for VirtualBox, uki, a unified kernel image, iso, a live ISO, and oci, a
// container image.
var ImageFormats = []string{"qcow2", "raw", "vmdk", "vhdx", "vhd", "vdi", "uki", "iso", "oci"}

// IsContainer reports whether the configuration builds an OCI container
// image (a root file system without kernel, boot loader or disk).
func (c *Config) IsContainer() bool { return c.Image.Format == "oci" }

// IsUKI reports whether the configuration builds a unified kernel image: a
// machine that boots from one EFI program, whose root file system is its
// initramfs, with no disk or boot loader.
func (c *Config) IsUKI() bool { return c.Image.Format == "uki" }

// IsISO reports whether the configuration builds a live ISO: a machine that
// starts from a CD or USB drive and runs from memory.
func (c *Config) IsISO() bool { return c.Image.Format == "iso" }

// HasDisk reports whether the configuration builds a disk image.
func (c *Config) HasDisk() bool { return !c.IsContainer() && !c.IsUKI() && !c.IsISO() }

// ImportsCredentials reports whether the image imports the hypervisor's
// credentials (system.import_credentials).
func (c *Config) ImportsCredentials() bool {
	return isOn(c.System.ImportCredentials)
}

// BootsUKI reports whether the firmware starts the disk's kernel as a UKI on
// the EFI system partition, rather than through GRUB.
func (c *Config) BootsUKI() bool { return c.HasDisk() && c.Boot.Loader == "uki" }

// IsRaspberryPi reports whether the disk starts a 64-bit Raspberry Pi: its
// firmware starts U-Boot, which starts GRUB or the UKI as UEFI firmware does.
func (c *Config) IsRaspberryPi() bool { return c.Kernel.Flavour == "rpi" }

// Signed reports whether the image's UKI is signed for Secure Boot.
func (c *Config) Signed() bool { return c.Boot.SecureBoot != SecureBoot{} }

func isOn(b *bool) bool { return b != nil && *b }

// TinyCloudProviders are the clouds Alpine's tiny-cloud supports.
var TinyCloudProviders = []string{"aws", "azure", "digitalocean", "gcp", "hetzner", "incus", "nocloud", "oci", "scaleway"}

// Guest IDs are limited to the 65536 IDs a rootless build maps; ordinary users
// also stay below nobody (65534).
const (
	maxUserID = 65533
	maxFileID = 65535
)

// Load loads and validates the configuration at path.
func Load(path string) (*Config, error) { return LoadWith(path, nil) }

// LoadWith loads the configuration at path with the files it extends and the
// given "table.key=value" overrides applied (see compose).
func LoadWith(path string, overrides []string) (*Config, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve config path: %w", err)
	}
	b, err := os.ReadFile(abs)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%s does not exist; crampon new makes one", path)
	} else if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	files, composed := []string{filepath.Base(abs)}, len(overrides) > 0 || extends(b)
	if composed {
		if b, files, err = compose(abs, b, overrides); err != nil {
			return nil, err
		}
	}
	var cfg Config
	decoder := toml.NewDecoder(bytes.NewReader(b))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&cfg); err != nil {
		return nil, decodeError(err, composed)
	}
	sum := sha256.Sum256(b)
	cfg.SourcePath, cfg.SourceDir, cfg.SourceSHA256 = abs, filepath.Dir(abs), hex.EncodeToString(sum[:])
	cfg.SourceFiles, cfg.Overrides = files, append([]string(nil), overrides...)
	if err := expandDirectories(&cfg); err != nil {
		return nil, err
	}
	applyDefaults(&cfg)
	if err := validate(&cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// decodeError names the key and line of what go-toml rejects. It never quotes
// the line, which may hold a secret. A composed document's lines are in no file.
func decodeError(err error, composed bool) error {
	at := func(e *toml.DecodeError, what string) error {
		if key := strings.Join(e.Key(), "."); key != "" {
			what = key + ": " + what
		}
		if line, _ := e.Position(); !composed {
			what = fmt.Sprintf("line %d: %s", line, what)
		}
		return errors.New(what)
	}
	var unknown *toml.StrictMissingError
	if errors.As(err, &unknown) {
		var errs []error
		for i := range unknown.Errors {
			errs = append(errs, at(&unknown.Errors[i], "unknown setting"))
		}
		return errors.Join(errs...)
	}
	var one *toml.DecodeError
	if errors.As(err, &one) {
		return at(one, strings.TrimPrefix(one.Error(), "toml: "))
	}
	return fmt.Errorf("decode TOML: %w", err)
}

// expandDirectories replaces each [[files]] entry whose source is a directory
// with an entry for every file below it. Validation then checks each of them,
// and refuses what is not a regular file.
func expandDirectories(c *Config) error {
	var files []File
	for i, f := range c.Files {
		f.entry = i
		if f.Source == nil || f.Content != nil || *f.Source == "" {
			files = append(files, f)
			continue
		}
		dir := *f.Source
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(c.SourceDir, dir)
		}
		if info, err := os.Lstat(dir); err != nil || !info.IsDir() || !within(c.SourceDir, dir) {
			files = append(files, f)
			continue
		}
		if f.Mode != "" {
			return fmt.Errorf("files[%d].mode: not for a directory, whose files get 0755 if their owner can execute them and 0644 otherwise", i)
		}
		before := len(files)
		err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(dir, p)
			if err != nil {
				return err
			}
			file, source := f, filepath.Join(*f.Source, rel)
			file.Source, file.Destination = &source, filepath.Join(f.Destination, rel)
			if info.Mode()&0o100 != 0 {
				file.Mode = "0755"
			}
			files = append(files, file)
			return nil
		})
		if err != nil {
			return fmt.Errorf("files[%d].source: %w", i, err)
		}
		if len(files) == before {
			return fmt.Errorf("files[%d].source: %q holds no files", i, *f.Source)
		}
	}
	c.Files = files
	return nil
}

func applyDefaults(c *Config) {
	if c.IsRaspberryPi() {
		c.System.Physical = true
		if c.Image.Arch == "" {
			c.Image.Arch = "aarch64"
		}
	}
	if c.Image.OutputDir == "" && c.Image.Name != "" {
		c.Image.OutputDir = filepath.Join("dist", c.Image.Name)
	}
	if c.Cloud.Init == "" {
		c.Cloud.Init = "none"
	}
	if c.System.ImportCredentials == nil {
		v := !c.IsContainer() && !c.System.Physical // which has no hypervisor
		c.System.ImportCredentials = &v
	}
	if c.IsContainer() {
		if c.Container.Tag == "" {
			c.Container.Tag = "latest"
		}
		if len(c.Container.Cmd) == 0 && len(c.Container.Entrypoint) == 0 {
			c.Container.Cmd = []string{"/bin/sh"}
		}
	}
	if c.Cloud.Init == "tiny-cloud" && len(c.Cloud.Providers) == 0 {
		c.Cloud.Providers = append([]string(nil), TinyCloudProviders...)
	}
	if c.Image.Format == "" {
		c.Image.Format = "qcow2"
		if c.System.Physical {
			c.Image.Format = "raw" // what a drive takes
		}
	}
	if c.Image.Size == "" {
		c.Image.Size = "2GiB"
		if c.System.Physical && !c.IsRaspberryPi() {
			// firmware for every device is most of a gigabyte
			c.Image.Size = "4GiB"
		}
	}
	if c.Image.Arch == "" {
		c.Image.Arch = "x86_64"
	}
	if c.Alpine.Mirror == "" {
		c.Alpine.Mirror = DefaultMirror
	}
	if c.Alpine.Repositories == nil {
		c.Alpine.Repositories = []string{"main"}
	}
	if c.Kernel.Flavour == "" {
		c.Kernel.Flavour = "virt"
		if c.System.Physical {
			c.Kernel.Flavour = "lts"
		}
	}
	if c.Kernel.Version == "" {
		c.Kernel.Version = "latest"
	}
	if c.Kernel.InitramfsFeatures == nil {
		c.Kernel.InitramfsFeatures = []string{"nvme", "scsi", "virtio"}
		if c.System.Physical || c.IsISO() {
			c.Kernel.InitramfsFeatures = []string{"ata", "mmc", "nvme", "scsi", "usb", "virtio"}
		}
	}
	if c.Boot.SerialConsole == nil {
		v := !c.IsContainer() && !c.System.Physical
		c.Boot.SerialConsole = &v
	}
	// Only the virt kernel builds the virtio console in.
	if c.Boot.VirtioConsole == nil {
		v := !c.IsContainer() && c.Kernel.Flavour == "virt"
		c.Boot.VirtioConsole = &v
	}
	if c.Boot.Mode == "" {
		c.Boot.Mode = "uefi"
	}
	if c.Boot.Loader == "" {
		c.Boot.Loader = c.bootLoader()
	}
	if c.System.Hostname == "" && hostRE.MatchString(c.Image.Name) {
		c.System.Hostname = c.Image.Name
		c.System.HostnameDefault = true
	}
	if c.System.Timezone == "" {
		c.System.Timezone = "UTC"
	}
	if c.Network.Mode == "" {
		c.Network.Mode = "dhcp"
	}
	if c.Network.Interface == "" {
		c.Network.Interface = "eth0"
		if c.HasWiFi() {
			c.Network.Interface = "wlan0"
		}
	}
	if c.SSH.Port == 0 {
		c.SSH.Port = 22
	}
	if c.Hooks.TimeoutSeconds == 0 {
		c.Hooks.TimeoutSeconds = 300
	}
	if c.FirstBoot.TimeoutSeconds == 0 {
		c.FirstBoot.TimeoutSeconds = 120
	}
	for i := range c.Users {
		if c.Users[i].GID == 0 {
			c.Users[i].GID = c.Users[i].UID
		}
		if c.Users[i].Home == "" {
			c.Users[i].Home = "/home/" + c.Users[i].Name
		}
		if c.Users[i].Shell == "" {
			c.Users[i].Shell = "/bin/ash"
		}
	}
	for i := range c.Files {
		if c.Files[i].Mode == "" {
			c.Files[i].Mode = "0644"
		}
	}
	if !filepath.IsAbs(c.Image.OutputDir) {
		c.Image.OutputDir = filepath.Join(c.SourceDir, c.Image.OutputDir)
	}
	c.Image.OutputDir = filepath.Clean(c.Image.OutputDir)
}

func validate(c *Config) error {
	var errs []error
	add := func(f string, a ...any) { errs = append(errs, fmt.Errorf(f, a...)) }
	if c.SchemaVersion != 1 {
		add("schema_version: expected 1")
	}
	if !nameRE.MatchString(c.Image.Name) || c.Image.Name == "." || c.Image.Name == ".." {
		add("image.name: must be letters, digits and . _ -")
	}
	if strings.ContainsFunc(c.Image.OutputDir, unicode.IsControl) {
		add("image.output_dir: must not contain control characters")
	}
	if !slices.Contains(ImageFormats, c.Image.Format) {
		add("image.format: must be one of %s", strings.Join(ImageFormats, ", "))
	}
	if _, ok := serialPorts[c.Image.Arch]; !ok {
		add("image.arch: must be x86_64 or aarch64")
	}
	if c.IsUKI() || c.IsISO() {
		// These are as large as their contents.
	} else if n, err := ParseSize(c.Image.Size); err != nil {
		add("image.size: %v", err)
	} else if n < 1<<30 {
		add("image.size: must be at least 1GiB")
	} else if n%512 != 0 {
		add("image.size: must be a multiple of 512 bytes")
	} else if c.Image.Format == "vhd" && n%(1<<20) != 0 {
		add("image.size: a vhd image must be a multiple of 1MiB")
	} else if c.IsRaspberryPi() && n > 2<<40 {
		add("image.size: must be at most 2TiB, all an MBR can hold, with kernel.flavour = \"rpi\"")
	}
	if c.Alpine.Branch != "latest-stable" && c.Alpine.Branch != "edge" && !branchRE.MatchString(c.Alpine.Branch) {
		add("alpine.branch: expected v<major>.<minor>, latest-stable, or edge")
	}
	if !plainHTTPS(c.Alpine.Mirror) {
		add("alpine.mirror: must be an HTTPS base URL without credentials, query, or fragment")
	}
	validateRepositories(c, add)
	validateCloud(c, add)
	validateContainer(c, add)
	validatePackages(c, add)
	if !slices.Contains([]string{"virt", "lts", "stable", "rpi"}, c.Kernel.Flavour) {
		add("kernel.flavour: must be virt, lts, stable, or rpi")
	}
	if c.IsRaspberryPi() {
		if c.Image.Arch != "aarch64" {
			add("kernel.flavour: rpi needs image.arch = \"aarch64\"")
		}
		// The port's name differs between models.
		if isOn(c.Boot.SerialConsole) {
			add("boot.serial_console: not supported with kernel.flavour = \"rpi\"")
		}
		// Nothing on a Raspberry Pi verifies U-Boot, and Alpine's trusts no key.
		if c.Signed() {
			add("boot.secure_boot: not supported with kernel.flavour = \"rpi\"")
		}
	}
	if c.Boot.ConsoleAutologin && len(c.Consoles()) == 0 {
		add("boot.console_autologin: needs boot.serial_console or boot.virtio_console")
	}
	// The kernel opens its console before any module loads, and only the virt
	// kernel builds the virtio console in (lts and stable have it as a module).
	if isOn(c.Boot.VirtioConsole) && c.Kernel.Flavour != "virt" {
		add("boot.virtio_console: needs kernel.flavour = \"virt\"")
	}
	if c.Kernel.Version != "latest" && !versionRE.MatchString(c.Kernel.Version) {
		add("kernel.version: must be latest or an exact APK version ending in -rN")
	}
	for _, f := range c.Kernel.InitramfsFeatures {
		if !nameRE.MatchString(f) {
			add("kernel.initramfs_features: malformed feature %q", f)
		}
	}
	if c.Boot.Mode != "uefi" {
		add("boot.mode: only uefi is supported")
	}
	if c.Boot.Loader != c.bootLoader() && !c.BootsUKI() {
		want := c.bootLoader()
		if c.HasDisk() {
			want += " or uki"
		}
		add("boot.loader: must be %s for image.format = %q", want, c.Image.Format)
	}
	validateSecureBoot(c, add)
	if c.System.Physical && !c.HasDisk() && !c.IsISO() {
		add("system.physical: only for disk images and image.format = \"iso\"")
	}
	if (c.IsUKI() || c.IsISO()) && c.System.GrowRoot {
		add("system.grow_root: image.format = %q has no disk", c.Image.Format)
	}
	if c.Boot.Persistence && !c.IsISO() {
		add("boot.persistence: needs image.format = \"iso\"")
	}
	if c.IsISO() && c.IsRaspberryPi() {
		add("image.format: kernel.flavour = \"rpi\" needs a disk image")
	}
	for _, f := range c.Files {
		// The kernel runs /init, which Crampon writes, as a UKI's first program.
		if c.IsUKI() && f.Destination == "/init" {
			add("files[%d].destination: path \"/init\" is managed or reserved", f.entry)
		}
	}
	if !hostRE.MatchString(c.System.Hostname) {
		add("system.hostname: must be letters, digits and - (it is image.name unless set)")
	}
	if c.System.Timezone == "Local" || strings.HasPrefix(c.System.Timezone, "/") || strings.Contains(c.System.Timezone, "..") {
		add("system.timezone: invalid timezone name")
	} else if _, err := time.LoadLocation(c.System.Timezone); err != nil {
		add("system.timezone: unknown timezone %q", c.System.Timezone)
	}
	if c.SSH.Port < 1 || c.SSH.Port > 65535 {
		add("ssh.port: must be 1-65535")
	}
	validateNetwork(c, add)
	if c.HasPodman() {
		validatePodman(c, add)
	}
	validateUsers(c, add)
	validateFiles(c, add)
	for i, p := range c.Hooks.Build {
		if err := validateInput(c.SourceDir, p); err != nil {
			add("hooks.build[%d]: %v", i, err)
		}
	}
	for i, p := range c.FirstBoot.Scripts {
		if err := validateInput(c.SourceDir, p); err != nil {
			add("first_boot.scripts[%d]: %v", i, err)
		}
	}
	if c.Network.Mode == "none" && c.FirstBoot.NeedsNetwork {
		add("first_boot.needs_network: incompatible with network.mode=none")
	}
	if c.Hooks.TimeoutSeconds < 1 || c.FirstBoot.TimeoutSeconds < 1 {
		add("hook timeouts must be positive")
	}
	return errors.Join(errs...)
}

func validateRepositories(c *Config, add func(string, ...any)) {
	seen := map[string]bool{}
	for _, r := range c.Alpine.Repositories {
		if seen[r] {
			add("alpine.repositories: duplicate %q", r)
		}
		seen[r] = true
		if r == "testing" {
			if c.Alpine.Branch != "edge" {
				add("alpine.repositories: testing needs alpine.branch = \"edge\"")
			}
		} else if r != "main" && r != "community" {
			add("alpine.repositories: unsupported repository %q", r)
		}
	}
	if !seen["main"] {
		add("alpine.repositories: main is required")
	}
	if c.System.GrowRoot && !seen["community"] {
		add("system.grow_root: add \"community\" to alpine.repositories, for cloud-utils-growpart")
	}
	keys := map[string]string{}
	for i, r := range c.Alpine.Extra {
		if !plainHTTPS(r.URL) || seen[r.URL] {
			// without the URL, as it may hold a login
			add("alpine.extra_repositories[%d].url: repeated, or not an HTTPS URL without credentials, query or fragment", i)
		}
		seen[r.URL] = true
		if err := validateRepositoryKey(c.SourceDir, r.KeyFile); err != nil {
			add("alpine.extra_repositories[%d].key_file: %v", i, err)
		}
		// apk finds a key by its file name.
		name := filepath.Base(r.KeyFile)
		if other, ok := keys[name]; ok && other != r.KeyFile {
			add("alpine.extra_repositories[%d].key_file: another key is called %q too", i, name)
		}
		keys[name] = r.KeyFile
	}
}

// plainHTTPS reports whether s is an HTTPS URL that apk can read from its
// repositories file, with nothing secret in it.
func plainHTTPS(s string) bool {
	u, err := url.Parse(s)
	return err == nil && u.Scheme == "https" && u.Host != "" && u.User == nil && u.RawQuery == "" && u.Fragment == "" && !strings.ContainsFunc(s, unicode.IsSpace)
}

func validateRepositoryKey(base, p string) error {
	b, err := readInput(base, p)
	if err != nil {
		return err
	}
	if block, rest := pem.Decode(b); block == nil || block.Type != "PUBLIC KEY" || len(bytes.TrimSpace(rest)) > 0 {
		return fmt.Errorf("%q must hold one PEM public key", p)
	}
	return nil
}

var (
	ociTagRE  = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
	ociNameRE = regexp.MustCompile(`^[a-z0-9]+([._-][a-z0-9]+)*$`)
	envRE     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
	ociUserRE = regexp.MustCompile(`^[a-z_][a-z0-9_-]*\$?(:[a-z_][a-z0-9_-]*)?$|^[0-9]+(:[0-9]+)?$`)
)

// validateContainer checks [container], which only an OCI image has, and
// rejects what only a bootable disk has.
func validateContainer(c *Config, add func(string, ...any)) {
	if !c.IsContainer() {
		ct := c.Container
		if ct.Tag != "" || ct.WorkingDir != "" || ct.User != "" || len(ct.Cmd)+len(ct.Entrypoint)+len(ct.Env) > 0 {
			add("container: only for image.format = \"oci\"")
		}
		return
	}
	for name, set := range map[string]bool{
		"boot.serial_console":       isOn(c.Boot.SerialConsole),
		"boot.virtio_console":       isOn(c.Boot.VirtioConsole),
		"boot.console_autologin":    c.Boot.ConsoleAutologin,
		"system.grow_root":          c.System.GrowRoot,
		"system.import_credentials": c.ImportsCredentials(),
		"cloud.init":                c.Cloud.Init != "none",
	} {
		if set {
			add("%s: an OCI image has no boot; remove it", name)
		}
	}
	if !ociNameRE.MatchString(c.Image.Name) {
		add("image.name: an OCI image name is lowercase letters, digits and . _ -")
	}
	if !ociTagRE.MatchString(c.Container.Tag) {
		add("container.tag: %q is not a valid image tag", c.Container.Tag)
	}
	for _, e := range c.Container.Env {
		if !envRE.MatchString(e) {
			add("container.env: %q is not KEY=value", e)
		}
	}
	if u := c.Container.User; u != "" && !ociUserRE.MatchString(u) {
		add("container.user: %q is not a user, uid or user:group", u)
	}
	if c.Container.WorkingDir != "" && !cleanAbsolute(c.Container.WorkingDir) {
		add("container.working_dir: must be a clean absolute path")
	}
}

// validateSecureBoot checks that the key pair can sign what the image boots.
func validateSecureBoot(c *Config, add func(string, ...any)) {
	if !c.Signed() {
		return
	}
	if !c.IsUKI() && !c.BootsUKI() {
		add("boot.secure_boot: needs boot.loader = \"uki\" or image.format = \"uki\"")
		return
	}
	var pair [2][]byte
	for i, in := range []struct{ field, path string }{{"certificate", c.Boot.SecureBoot.Certificate}, {"key", c.Boot.SecureBoot.Key}} {
		if in.path == "" {
			add("boot.secure_boot: needs both key and certificate")
			return
		}
		var err error
		if pair[i], err = readInput(c.SourceDir, in.path); err != nil {
			add("boot.secure_boot.%s: %v", in.field, err)
			return
		}
	}
	// It is published in the manifest, so nothing may accompany it, such as
	// the key in a combined file.
	const begin = "-----BEGIN CERTIFICATE-----"
	block, rest := pem.Decode(bytes.TrimSpace(pair[0]))
	if !bytes.HasPrefix(bytes.TrimSpace(pair[0]), []byte(begin)) || block == nil || block.Type != "CERTIFICATE" || len(bytes.TrimSpace(rest)) > 0 {
		add("boot.secure_boot.certificate: must be a PEM file with one certificate and nothing else")
		return
	}
	signer, err := tls.X509KeyPair(pair[0], pair[1])
	if err != nil {
		add("boot.secure_boot: not an unencrypted PEM key and its certificate: %v", err)
		return
	}
	// UEFI firmware checks RSA signatures of at least 2048 bits.
	if key, ok := signer.PrivateKey.(*rsa.PrivateKey); !ok || key.N.BitLen() < 2048 {
		add("boot.secure_boot.key: must be an RSA key of at least 2048 bits")
	}
}

func validatePodman(c *Config, add func(string, ...any)) {
	if !c.HasDisk() {
		add("podman: only for disk images")
	}
	if !slices.Contains(c.Alpine.Repositories, "community") {
		add("podman: add \"community\" to alpine.repositories")
	}
	seen := map[string]bool{}
	for i, image := range c.Podman.Images {
		if _, err := name.ParseReference(image, name.StrictValidation); err != nil || seen[image] {
			add("podman.images[%d]: %q is repeated, or not a full name such as docker.io/library/nginx:1.29", i, image)
		}
		seen[image] = true
	}
	for i, p := range c.Podman.Kube {
		if err := validateInput(c.SourceDir, p); err != nil {
			add("podman.kube[%d]: %v", i, err)
		}
		if base := filepath.Base(p); seen[base] || !nameRE.MatchString(base) {
			add("podman.kube[%d]: file name %q is repeated, or has more than letters, digits and . _ -", i, base)
		} else {
			seen[base] = true
		}
	}
}

func validateCloud(c *Config, add func(string, ...any)) {
	switch c.Cloud.Init {
	case "none", "cloud-init":
		if len(c.Cloud.Providers) > 0 {
			add("cloud.providers: only for cloud.init = \"tiny-cloud\"")
		}
		if c.Cloud.Init == "cloud-init" && !slices.Contains(c.Alpine.Repositories, "community") {
			add("cloud.init: add \"community\" to alpine.repositories, for cloud-init")
		}
	case "tiny-cloud":
		seen := map[string]bool{}
		for _, p := range c.Cloud.Providers {
			if !slices.Contains(TinyCloudProviders, p) || seen[p] {
				add("cloud.providers: %q is unknown or repeated; choose from %s", p, strings.Join(TinyCloudProviders, ", "))
			}
			seen[p] = true
		}
	default:
		add("cloud.init: must be none, tiny-cloud or cloud-init")
	}
}

func validatePackages(c *Config, add func(string, ...any)) {
	seen := map[string]bool{}
	for _, p := range c.Alpine.Packages {
		if !packageRE.MatchString(p) {
			add("alpine.packages: %q: use name or name=1.2.3-r0", p)
			continue
		}
		n := strings.SplitN(p, "=", 2)[0]
		if seen[n] {
			add("alpine.packages: conflicting request for %q", n)
		}
		seen[n] = true
		if kernelPackageRE.MatchString(n) {
			add("alpine.packages: select kernel packages through [kernel]")
		}
	}
}

func validateNetwork(c *Config, add func(string, ...any)) {
	switch c.Network.Mode {
	case "dhcp", "none":
		if c.Network.Address != "" || c.Network.Gateway != "" || len(c.Network.DNS) > 0 {
			add("network: address, gateway and dns are not allowed with %s", c.Network.Mode)
		}
		if c.Network.Mode == "none" && c.Network.Address6+c.Network.Gateway6 != "" {
			add("network: address6 and gateway6 are not allowed with none")
		}
	case "static":
		// An IPv6 address will do.
		if c.Network.Address != "" || c.Network.Gateway != "" || c.Network.Address6 == "" {
			ip, _, err := net.ParseCIDR(c.Network.Address)
			if err != nil || ip.To4() == nil {
				add("network.address: expected IPv4 CIDR")
			}
		}
		if c.Network.Gateway != "" && net.ParseIP(c.Network.Gateway).To4() == nil {
			add("network.gateway: expected IPv4")
		}
		for _, d := range c.Network.DNS {
			if net.ParseIP(d) == nil {
				add("network.dns: expected an IP address, got %q", d)
			}
		}
	default:
		add("network.mode: must be dhcp, static, or none")
	}
	if c.Network.Address6 != "" || c.Network.Gateway6 != "" {
		unicast6 := func(ip net.IP) bool {
			return ip.To4() == nil && (ip.IsGlobalUnicast() || ip.IsLinkLocalUnicast())
		}
		if ip, _, _ := net.ParseCIDR(c.Network.Address6); !unicast6(ip) {
			add("network.address6: expected IPv6 CIDR")
		}
		if gw := net.ParseIP(c.Network.Gateway6); unicast6(gw) {
			c.Network.Gateway6 = gw.String() // ifup takes one that ends as IPv4 does for IPv4
		} else if c.Network.Gateway6 != "" {
			add("network.gateway6: expected IPv6")
		}
	}
	if !nameRE.MatchString(c.Network.Interface) || len(c.Network.Interface) > 15 {
		add("network.interface: invalid interface name")
	}
	if c.Network.MAC != "" {
		mac, err := net.ParseMAC(c.Network.MAC)
		if err != nil || len(mac) != 6 {
			add("network.mac: expected a 48-bit MAC address")
		} else {
			c.Network.MAC = mac.String()
		}
		if c.Network.Mode == "none" {
			add("network.mac: incompatible with network.mode = none")
		}
	}
	if c.HasWiFi() {
		validateWiFi(c, add)
	}
}

func validateWiFi(c *Config, add func(string, ...any)) {
	w := c.Network.WiFi
	if c.IsContainer() || c.Kernel.Flavour == "virt" {
		add("network.wifi: needs a kernel with Wi-Fi drivers: kernel.flavour = \"lts\", \"stable\" or \"rpi\"")
	}
	if c.Network.Mode == "none" {
		add("network.wifi: incompatible with network.mode = none")
	}
	if c.Network.MAC != "" {
		add("network.wifi: incompatible with network.mac")
	}
	if c.Cloud.Init != "none" {
		add("network.wifi: incompatible with cloud.init, which sets up the network itself")
	}
	if w.SSID == "" || len(w.SSID) > 32 || strings.ContainsFunc(w.SSID, unicode.IsControl) {
		add("network.wifi.ssid: must be 1 to 32 bytes without control characters")
	}
	if !countryRE.MatchString(w.Country) || w.Country == "UK" {
		add("network.wifi.country: must be a two-letter ISO 3166 code, such as \"GB\" (not \"UK\")")
	}
	if _, err := c.WiFiPassphrase(); err != nil {
		add("network.wifi.passphrase_file: %v", err)
	}
}

// WiFiPassphrase reads the wireless network's passphrase. Its errors never
// hold any of it.
func (c *Config) WiFiPassphrase() (string, error) {
	f, err := OpenInput(c.SourceDir, c.Network.WiFi.PassphraseFile)
	if err != nil {
		// Without the name, in case it is the passphrase itself.
		var cause syscall.Errno
		if errors.As(err, &cause) {
			return "", fmt.Errorf("cannot open the file it names: %w", cause)
		}
		return "", errors.New("must name a regular file beside the configuration")
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 1<<10))
	if err != nil {
		return "", err
	}
	p := strings.TrimSuffix(strings.TrimSuffix(string(b), "\n"), "\r")
	if !passphraseRE.MatchString(p) {
		return "", errors.New("must hold one line of 8 to 63 printable ASCII characters")
	}
	return p, nil
}

func validateUsers(c *Config, add func(string, ...any)) {
	names, ids, gids, keyed := map[string]bool{}, map[int]bool{}, map[int]bool{}, false
	for i, u := range c.Users {
		if !nameRE.MatchString(u.Name) || u.Name == "root" {
			add("users[%d].name: must be letters, digits and . _ -, and not root", i)
		}
		if u.UID < 1000 {
			add("users[%d].uid: must be at least 1000", i)
		}
		if u.GID < 1000 {
			add("users[%d].gid: must be at least 1000", i)
		}
		if u.UID > maxUserID || u.GID > maxUserID {
			add("users[%d]: uid and gid must be at most %d", i, maxUserID)
		}
		if names[u.Name] || ids[u.UID] || gids[u.GID] {
			add("users[%d]: duplicate name, UID, or GID", i)
		}
		names[u.Name], ids[u.UID], gids[u.GID] = true, true, true
		if !cleanAbsolute(u.Home) {
			add("users[%d].home: must be a clean absolute guest path", i)
		}
		if !cleanAbsolute(u.Shell) {
			add("users[%d].shell: must be a clean absolute guest path", i)
		}
		for _, g := range u.Groups {
			if !nameRE.MatchString(g) {
				add("users[%d].groups: invalid group name %q", i, g)
			}
		}
		if len(u.AuthorizedKeysFiles) > 0 {
			keyed = true
		}
		for _, p := range u.AuthorizedKeysFiles {
			if err := validatePublicKeys(c.SourceDir, p); err != nil {
				add("users[%d].authorized_keys_files: %v", i, err)
			}
		}
	}
	// A cloud image takes its keys from the instance metadata instead.
	if c.SSH.Enabled && !keyed && c.Cloud.Init == "none" {
		add("ssh.enabled: requires a non-root user with an authorised key")
	}
}

// validatePublicKeys keeps out a private key, which the image would give away.
func validatePublicKeys(base, p string) error {
	b, err := readInput(base, p)
	if err != nil {
		return err
	}
	if _, _, _, _, err := ssh.ParseAuthorizedKey(b); err != nil || bytes.Contains(b, []byte("PRIVATE KEY")) {
		return fmt.Errorf("%q must hold SSH public keys, and no private key", p)
	}
	return nil
}

func validateFiles(c *Config, add func(string, ...any)) {
	all, seen := map[string]bool{}, map[string]bool{}
	for _, f := range c.Files {
		all[f.Destination] = true
	}
	for _, f := range c.Files {
		i := f.entry
		if (f.Source == nil) == (f.Content == nil) {
			add("files[%d]: exactly one of source or content is required", i)
		}
		if err := validateDestination(f.Destination); err != nil {
			add("files[%d].destination: %v", i, err)
		}
		for _, u := range c.Users {
			if f.Destination == u.Home || strings.HasPrefix(u.Home, f.Destination+"/") {
				add("files[%d].destination: %q would replace the home directory of user %q", i, f.Destination, u.Name)
			}
		}
		if seen[f.Destination] {
			add("files[%d].destination: duplicate %q", i, f.Destination)
		}
		seen[f.Destination] = true
		for p := filepath.Dir(f.Destination); len(p) > 1; p = filepath.Dir(p) {
			if all[p] {
				add("files[%d].destination: %q is inside file destination %q", i, f.Destination, p)
			}
		}
		if p := f.Destination; c.BootsUKI() && (p == "/etc/kernel-hooks.d/secureboot.conf" || p == "/etc/uefi-keys" || strings.HasPrefix(p, "/etc/uefi-keys/")) {
			add("files[%d].destination: %s is written from [boot]", i, p)
		}
		if p := f.Destination; c.HasWiFi() && (p == "/etc/wpa_supplicant" || p == "/etc/wpa_supplicant/wpa_supplicant.conf" || p == "/etc/conf.d/wpa_supplicant") {
			add("files[%d].destination: %s is written from network.wifi", i, p)
		}
		if f.Destination == "/etc/resolv.conf" && c.Network.Mode == "static" && len(c.Network.DNS) > 0 {
			add("files[%d].destination: /etc/resolv.conf is written from network.dns", i)
		}
		if f.UID < 0 || f.GID < 0 || f.UID > maxFileID || f.GID > maxFileID {
			add("files[%d]: uid and gid must be between 0 and %d", i, maxFileID)
		}
		if f.Source != nil {
			if err := validateInput(c.SourceDir, *f.Source); err != nil {
				add("files[%d].source: %v", i, err)
			}
		}
		mode, err := strconv.ParseUint(f.Mode, 8, 12)
		if err != nil || len(f.Mode) != 4 || mode&07000 != 0 {
			add("files[%d].mode: expected ordinary four-digit octal permissions", i)
		}
	}
}

func cleanAbsolute(p string) bool {
	return filepath.IsAbs(p) && filepath.Clean(p) == p && p != "/"
}

func validateDestination(p string) error {
	if !cleanAbsolute(p) {
		return errors.New("must be a clean absolute guest path")
	}
	for _, r := range reservedPaths {
		if p == r || strings.HasPrefix(p, r+"/") {
			return fmt.Errorf("path %q is managed or reserved", p)
		}
		if strings.HasPrefix(r, p+"/") {
			return fmt.Errorf("path %q contains the managed path %q", p, r)
		}
	}
	return nil
}
func validateInput(base, p string) error {
	f, err := OpenInput(base, p)
	if err != nil {
		return err
	}
	return f.Close()
}

// readInput reads a small input, such as a key.
func readInput(base, p string) ([]byte, error) {
	f, err := OpenInput(base, p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, 1<<20))
}

// OpenInput opens the local input p for reading. Symlinks in the directories
// leading to p are resolved, and the real path must stay inside base; p itself
// must be a regular file rather than a symlink. The file is opened through an
// os.Root on the resolved base, so a path changed after the check still cannot
// leave it, and non-blocking, so a FIFO swapped in cannot stall the build.
// Staging opens inputs through this function too.
func OpenInput(base, p string) (*os.File, error) {
	full := p
	if !filepath.IsAbs(full) {
		full = filepath.Join(base, full)
	}
	full = filepath.Clean(full)
	if !within(base, full) {
		return nil, fmt.Errorf("%q is outside the configuration's directory: copy it there", p)
	}
	info, err := os.Lstat(full)
	if err != nil {
		return nil, fmt.Errorf("%q: %w", p, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%q: symlinks are not allowed", p)
	}
	realBase, err := filepath.EvalSymlinks(base)
	if err != nil {
		return nil, fmt.Errorf("resolve configuration directory: %w", err)
	}
	realFull, err := filepath.EvalSymlinks(full)
	if err != nil {
		return nil, fmt.Errorf("%q: %w", p, err)
	}
	if !within(realBase, realFull) {
		return nil, fmt.Errorf("%q escapes the configuration directory through a symlink", p)
	}
	rel, err := filepath.Rel(realBase, realFull)
	if err != nil {
		return nil, fmt.Errorf("%q: %w", p, err)
	}
	root, err := os.OpenRoot(realBase)
	if err != nil {
		return nil, fmt.Errorf("%q: %w", p, err)
	}
	defer root.Close()
	f, err := root.OpenFile(rel, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("%q: %w", p, err)
	}
	opened, err := f.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		_ = f.Close()
		if err == nil && !opened.Mode().IsRegular() {
			return nil, fmt.Errorf("%q: must be a regular file", p)
		}
		return nil, fmt.Errorf("%q: changed while it was being opened", p)
	}
	return f, nil
}

func within(base, path string) bool {
	rel, err := filepath.Rel(base, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func ParseSize(v string) (uint64, error) {
	mult := uint64(1)
	raw := v
	if strings.HasSuffix(v, "MiB") {
		mult, raw = 1<<20, strings.TrimSuffix(v, "MiB")
	} else if strings.HasSuffix(v, "GiB") {
		mult, raw = 1<<30, strings.TrimSuffix(v, "GiB")
	}
	if raw == "" || strings.HasPrefix(raw, "+") || strings.HasPrefix(raw, "-") {
		return 0, errors.New("expected positive integer bytes, MiB, or GiB")
	}
	n, err := strconv.ParseUint(raw, 10, 64)
	if err != nil || n == 0 {
		return 0, errors.New("expected positive integer bytes, MiB, or GiB")
	}
	if n > ^uint64(0)/mult {
		return 0, errors.New("size overflows uint64")
	}
	return n * mult, nil
}

// Summary is what a build of c is, as validate --json and a manifest report
// it. An OCI image has no kernel or boot loader, so no kernel or boot; its
// size caps its files.
func (c *Config) Summary() Summary {
	s := Summary{Name: c.Image.Name, OutputDir: c.Image.OutputDir, Format: c.Image.Format, Size: c.Image.Size, Architecture: c.Image.Arch, AlpineBranch: c.Alpine.Branch, Kernel: "linux-" + c.Kernel.Flavour + "@" + c.Kernel.Version, Boot: c.Boot.Mode + "/" + c.Boot.Loader, SecureBoot: c.Signed(), Packages: append([]string{}, c.Alpine.Packages...), FileCount: len(c.Files), BuildHookCount: len(c.Hooks.Build), FirstBootScriptCount: len(c.FirstBoot.Scripts)}
	if c.IsContainer() {
		s.Kernel, s.Boot = "", ""
	}
	return s
}
func WriteSummary(w io.Writer, c *Config) {
	s := c.Summary()
	// A UKI or ISO has no size to configure.
	what := s.Architecture + ", " + s.Format
	if !c.IsUKI() && !c.IsISO() {
		what += ", " + s.Size
	}
	fmt.Fprintf(w, "image: %s (%s)\noutput: %s\nalpine: %s\n", s.Name, what, s.OutputDir, s.AlpineBranch)
	if !c.IsContainer() {
		signed := ""
		if s.SecureBoot {
			signed = " (signed for Secure Boot)"
		}
		fmt.Fprintf(w, "kernel: %s\nboot: %s%s\n", s.Kernel, s.Boot, signed)
	}
	fmt.Fprintf(w, "packages: %d requested\nfiles: %d; build hooks: %d; first-boot scripts: %d\n", len(s.Packages), s.FileCount, s.BuildHookCount, s.FirstBootScriptCount)
	if !c.SSH.Enabled && slices.ContainsFunc(c.Users, func(u User) bool { return len(u.AuthorizedKeysFiles) > 0 }) {
		fmt.Fprintln(w, "note: users have SSH keys, but ssh.enabled is not set: Crampon adds no SSH server")
	}
}

// serialPorts maps each supported architecture to the serial port of QEMU's
// standard machine for it (q35's 16550, virt's PL011).
var serialPorts = map[string]string{"x86_64": "ttyS0", "aarch64": "ttyAMA0"}

// virtioConsole is the first virtio console's device.
const virtioConsole = "hvc0"

// screen is the first virtual terminal, on a physical machine's display.
const screen = "tty1"

// Consoles returns the console devices that get Crampon's getty: the serial
// port and then the virtio console, as enabled, and the screen of a physical
// machine that logs root in. Alpine's own getty is on the screen otherwise.
func (c *Config) Consoles() []string {
	var out []string
	if isOn(c.Boot.SerialConsole) {
		out = append(out, serialPorts[c.Image.Arch])
	}
	if isOn(c.Boot.VirtioConsole) {
		out = append(out, virtioConsole)
	}
	if c.System.Physical && c.Boot.ConsoleAutologin {
		out = append(out, screen)
	}
	return out
}

// bootLoader is what starts the kernel by default: GRUB on a disk, and the
// firmware itself for a UKI.
func (c *Config) bootLoader() string {
	if c.IsUKI() {
		return "none"
	}
	return "grub"
}

// KernelArgs returns the kernel command line after root=UUID=...: the root
// file system's type, the initramfs modules to load and the consoles. The
// last console the VM has becomes /dev/console: hvc0 under vmspawn, otherwise
// the serial port, and on a physical machine the screen. A UKI or live ISO has
// no root= and no Alpine initramfs to load modules. The initramfs of Alpine 3.23 and
// 3.24 cannot mount the root file system without its type.
func (c *Config) KernelArgs() string {
	var args []string
	if c.HasDisk() {
		args = append(args, "rootfstype=ext4", "modules="+strings.Join(c.Kernel.InitramfsFeatures, ","))
	}
	for _, port := range c.Consoles() {
		switch port {
		case screen: // below
		case virtioConsole:
			args = append(args, "console="+port)
		default:
			args = append(args, "console="+port+",115200")
		}
	}
	if c.IsRaspberryPi() {
		// linux-rpi makes the serial port of most models only with this, which
		// the device tree's own command line has but a boot loader's replaces.
		args = append(args, "8250.nr_uarts=1")
	}
	if c.System.Physical {
		args = append(args, "console=tty0")
	}
	return strings.Join(args, " ")
}

// EffectivePackages returns user requests plus feature packages owned by
// Crampon. The result is deterministic and preserves user declaration order.
func (c *Config) EffectivePackages() []string {
	out := append([]string(nil), c.Alpine.Packages...)
	seen := make(map[string]bool, len(out))
	for _, p := range out {
		seen[strings.SplitN(p, "=", 2)[0]] = true
	}
	add := func(names ...string) {
		for _, name := range names {
			if !seen[name] {
				out = append(out, name)
				seen[name] = true
			}
		}
	}
	if c.BootsUKI() {
		add("secureboot-hook", "systemd-efistub")
	} else if c.HasDisk() {
		add("grub", "grub-efi")
	}
	if c.IsRaspberryPi() {
		// linux-rpi brings the firmware of its Wi-Fi and Bluetooth.
		add("raspberrypi-bootloader", "u-boot-raspberrypi")
	} else if c.System.Physical && !slices.ContainsFunc(out, func(p string) bool { return strings.HasPrefix(p, "linux-firmware") }) {
		add("linux-firmware")
	}
	if c.System.GrowRoot {
		add("cloud-utils-growpart", "e2fsprogs-extra")
	}
	if c.HasWiFi() {
		add("wpa_supplicant", "wireless-regdb")
	}
	if c.HasPodman() {
		// Its networks need nft since Podman 6 and iptables before, which its
		// packages do not bring. With both, apk upgrade can cross over.
		add("podman", "iptables", "nftables")
	}
	switch c.Cloud.Init {
	case "tiny-cloud":
		add("tiny-cloud-openrc")
		for _, p := range c.Cloud.Providers {
			add("tiny-cloud-" + p)
		}
	case "cloud-init":
		add("cloud-init")
	}
	if c.System.Timezone != "UTC" {
		add("tzdata")
	}
	if c.SSH.Enabled {
		add("openssh-server")
		if c.ImportsCredentials() {
			add("socat", "setpriv")
		}
	}
	return out
}
