// Package config loads and validates Crampon's versioned TOML schema.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
)

var (
	nameRE        = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	hostRE        = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)
	packageRE     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9+_.-]*(?:=[A-Za-z0-9][A-Za-z0-9+_.~-]*-r[0-9]+)?$`)
	branchRE      = regexp.MustCompile(`^v[0-9]+\.[0-9]+$`)
	versionRE     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9+_.~-]*-r[0-9]+$`)
	reservedPaths = []string{"/boot", "/dev", "/proc", "/run", "/sys", "/mnt", "/etc/apk", "/etc/passwd", "/etc/group", "/etc/shadow", "/etc/hostname", "/etc/network", "/etc/ssh", "/etc/localtime", "/etc/timezone", "/etc/alpine-release", "/var/lib/crampon"}
)

func Load(path string) (*Config, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve config path: %w", err)
	}
	b, err := os.ReadFile(abs)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	var cfg Config
	decoder := toml.NewDecoder(bytes.NewReader(b))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("decode TOML: %w", err)
	}
	cfg.SourcePath, cfg.SourceDir = abs, filepath.Dir(abs)
	applyDefaults(&cfg)
	if err := validate(&cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func applyDefaults(c *Config) {
	if c.Image.OutputDir == "" && c.Image.Name != "" {
		c.Image.OutputDir = filepath.Join("dist", c.Image.Name)
	}
	if c.Image.Format == "" {
		c.Image.Format = "qcow2"
	}
	if c.Image.Size == "" {
		c.Image.Size = "2GiB"
	}
	if c.Image.Arch == "" {
		c.Image.Arch = "x86_64"
	}
	if c.Alpine.Mirror == "" {
		c.Alpine.Mirror = "https://dl-cdn.alpinelinux.org/alpine"
	}
	if c.Alpine.Repositories == nil {
		c.Alpine.Repositories = []string{"main"}
	}
	if c.Kernel.Flavour == "" {
		c.Kernel.Flavour = "virt"
	}
	if c.Kernel.Version == "" {
		c.Kernel.Version = "latest"
	}
	if c.Kernel.InitramfsFeatures == nil {
		c.Kernel.InitramfsFeatures = []string{"scsi", "virtio"}
	}
	if c.Boot.Mode == "" {
		c.Boot.Mode = "uefi"
	}
	if c.Boot.Loader == "" {
		c.Boot.Loader = "grub"
	}
	if c.System.Hostname == "" && hostRE.MatchString(c.Image.Name) {
		c.System.Hostname = c.Image.Name
	}
	if c.System.Timezone == "" {
		c.System.Timezone = "UTC"
	}
	if c.Network.Mode == "" {
		c.Network.Mode = "dhcp"
	}
	if c.Network.Interface == "" {
		c.Network.Interface = "eth0"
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
		add("image.name: must be filename-safe")
	}
	if c.Image.Format != "qcow2" && c.Image.Format != "raw" {
		add("image.format: must be qcow2 or raw")
	}
	if c.Image.Arch != "x86_64" {
		add("image.arch: only x86_64 is supported in v1")
	}
	if n, err := ParseSize(c.Image.Size); err != nil {
		add("image.size: %v", err)
	} else if n < 1<<30 {
		add("image.size: must be at least 1GiB")
	}
	if c.Alpine.Branch != "latest-stable" && c.Alpine.Branch != "edge" && !branchRE.MatchString(c.Alpine.Branch) {
		add("alpine.branch: expected v<major>.<minor>, latest-stable, or edge")
	}
	if u, err := url.Parse(c.Alpine.Mirror); err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		add("alpine.mirror: must be an HTTPS base URL without credentials, query, or fragment")
	}
	validateRepositories(c, add)
	validatePackages(c, add)
	if c.Kernel.Flavour != "virt" && c.Kernel.Flavour != "lts" && c.Kernel.Flavour != "stable" {
		add("kernel.flavour: must be virt, lts, or stable")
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
	if c.Boot.Loader != "grub" {
		add("boot.loader: only grub is supported")
	}
	if !hostRE.MatchString(c.System.Hostname) {
		add("system.hostname: invalid short hostname")
	}
	if strings.HasPrefix(c.System.Timezone, "/") || strings.Contains(c.System.Timezone, "..") {
		add("system.timezone: invalid timezone name")
	} else if _, err := time.LoadLocation(c.System.Timezone); err != nil {
		add("system.timezone: unknown timezone %q", c.System.Timezone)
	}
	if c.SSH.Port < 1 || c.SSH.Port > 65535 {
		add("ssh.port: must be 1-65535")
	}
	validateNetwork(c, add)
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
		if r != "main" && r != "community" && (r != "testing" || c.Alpine.Branch != "edge") {
			add("alpine.repositories: unsupported repository %q", r)
		}
	}
	if !seen["main"] {
		add("alpine.repositories: main is required")
	}
}

func validatePackages(c *Config, add func(string, ...any)) {
	seen := map[string]bool{}
	for _, p := range c.Alpine.Packages {
		if !packageRE.MatchString(p) {
			add("alpine.packages: malformed request %q", p)
			continue
		}
		n := strings.SplitN(p, "=", 2)[0]
		if seen[n] {
			add("alpine.packages: conflicting request for %q", n)
		}
		seen[n] = true
		if strings.HasPrefix(n, "linux-") {
			add("alpine.packages: select kernel packages through [kernel]")
		}
	}
}

func validateNetwork(c *Config, add func(string, ...any)) {
	switch c.Network.Mode {
	case "dhcp", "none":
		if c.Network.Address != "" || c.Network.Gateway != "" || len(c.Network.DNS) > 0 {
			add("network: static fields are not allowed with %s", c.Network.Mode)
		}
	case "static":
		ip, _, err := net.ParseCIDR(c.Network.Address)
		if err != nil || ip.To4() == nil {
			add("network.address: expected IPv4 CIDR")
		}
		if c.Network.Gateway != "" && net.ParseIP(c.Network.Gateway).To4() == nil {
			add("network.gateway: expected IPv4")
		}
		for _, d := range c.Network.DNS {
			if net.ParseIP(d).To4() == nil {
				add("network.dns: expected IPv4, got %q", d)
			}
		}
	default:
		add("network.mode: must be dhcp, static, or none")
	}
	if !nameRE.MatchString(c.Network.Interface) {
		add("network.interface: invalid interface name")
	}
}

func validateUsers(c *Config, add func(string, ...any)) {
	names, ids, keyed := map[string]bool{}, map[int]bool{}, false
	for i, u := range c.Users {
		if !nameRE.MatchString(u.Name) {
			add("users[%d].name: invalid", i)
		}
		if u.UID < 1000 {
			add("users[%d].uid: must be at least 1000", i)
		}
		if names[u.Name] || ids[u.UID] {
			add("users[%d]: duplicate name or UID", i)
		}
		names[u.Name], ids[u.UID] = true, true
		if len(u.AuthorizedKeysFiles) > 0 {
			keyed = true
		}
		for _, p := range u.AuthorizedKeysFiles {
			if err := validateInput(c.SourceDir, p); err != nil {
				add("users[%d].authorized_keys_files: %v", i, err)
			}
		}
	}
	if c.SSH.Enabled && !keyed {
		add("ssh.enabled: requires a non-root user with an authorized key")
	}
}

func validateFiles(c *Config, add func(string, ...any)) {
	seen := map[string]bool{}
	for i, f := range c.Files {
		if (f.Source == nil) == (f.Content == nil) {
			add("files[%d]: exactly one of source or content is required", i)
		}
		if err := validateDestination(f.Destination); err != nil {
			add("files[%d].destination: %v", i, err)
		}
		if seen[f.Destination] {
			add("files[%d].destination: duplicate %q", i, f.Destination)
		}
		seen[f.Destination] = true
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

func validateDestination(p string) error {
	if !filepath.IsAbs(p) || filepath.Clean(p) != p || p == "/" {
		return errors.New("must be a clean absolute guest path")
	}
	for _, r := range reservedPaths {
		if p == r || strings.HasPrefix(p, r+"/") {
			return fmt.Errorf("path %q is managed or reserved", p)
		}
	}
	return nil
}
func validateInput(base, p string) error {
	full := p
	if !filepath.IsAbs(full) {
		full = filepath.Join(base, full)
	}
	full = filepath.Clean(full)
	rel, err := filepath.Rel(base, full)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("%q escapes the configuration directory", p)
	}
	info, err := os.Lstat(full)
	if err != nil {
		return fmt.Errorf("%q: %w", p, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%q: symlinks are not allowed", p)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%q: must be a regular file", p)
	}
	return nil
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

func (c *Config) Summary() Summary {
	return Summary{Name: c.Image.Name, OutputDir: c.Image.OutputDir, Format: c.Image.Format, Size: c.Image.Size, Architecture: c.Image.Arch, AlpineBranch: c.Alpine.Branch, Kernel: "linux-" + c.Kernel.Flavour + "@" + c.Kernel.Version, Boot: c.Boot.Mode + "/" + c.Boot.Loader, Packages: append([]string(nil), c.Alpine.Packages...), FileCount: len(c.Files), BuildHookCount: len(c.Hooks.Build), FirstBootScriptCount: len(c.FirstBoot.Scripts)}
}
func WriteSummary(w io.Writer, c *Config) {
	s := c.Summary()
	fmt.Fprintf(w, "image: %s (%s, %s, %s)\noutput: %s\nalpine: %s\nkernel: %s\nboot: %s\npackages: %d requested\nfiles: %d; build hooks: %d; first-boot scripts: %d\n", s.Name, s.Architecture, s.Format, s.Size, s.OutputDir, s.AlpineBranch, s.Kernel, s.Boot, len(s.Packages), s.FileCount, s.BuildHookCount, s.FirstBootScriptCount)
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
	add("grub", "grub-efi")
	if c.System.Timezone != "UTC" {
		add("tzdata")
	}
	if c.SSH.Enabled {
		add("openssh-server")
	}
	return out
}
