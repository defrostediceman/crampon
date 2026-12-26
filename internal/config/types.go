package config

type Config struct {
	SchemaVersion int       `toml:"schema_version" json:"schema_version"`
	Image         Image     `toml:"image" json:"image"`
	Alpine        Alpine    `toml:"alpine" json:"alpine"`
	Kernel        Kernel    `toml:"kernel" json:"kernel"`
	Boot          Boot      `toml:"boot" json:"boot"`
	System        System    `toml:"system" json:"system"`
	Network       Network   `toml:"network" json:"network"`
	SSH           SSH       `toml:"ssh" json:"ssh"`
	Users         []User    `toml:"users" json:"users"`
	Files         []File    `toml:"files" json:"files"`
	Services      Services  `toml:"services" json:"services"`
	Hooks         Hooks     `toml:"hooks" json:"hooks"`
	FirstBoot     FirstBoot `toml:"first_boot" json:"first_boot"`
	Cloud         Cloud     `toml:"cloud" json:"cloud"`
	Container     Container `toml:"container" json:"container"`
	Podman        Podman    `toml:"podman" json:"podman"`
	SourcePath    string    `toml:"-" json:"-"`
	SourceDir     string    `toml:"-" json:"-"`
	// SourceSHA256 is the digest of the configuration that was decoded: the
	// file itself, or the composed document when it extends another file or
	// overrides were given.
	SourceSHA256 string `toml:"-" json:"-"`
	// SourceFiles are the configuration files read, base first, relative to
	// SourceDir; Overrides are the --set overrides applied.
	SourceFiles []string `toml:"-" json:"-"`
	Overrides   []string `toml:"-" json:"-"`
}

type Image struct {
	Name      string `toml:"name" json:"name"`
	OutputDir string `toml:"output_dir" json:"output_dir"`
	Format    string `toml:"format" json:"format"`
	Size      string `toml:"size" json:"size"`
	Arch      string `toml:"arch" json:"arch"`
}
type Alpine struct {
	Branch       string   `toml:"branch" json:"branch"`
	Mirror       string   `toml:"mirror" json:"mirror"`
	Repositories []string `toml:"repositories" json:"repositories"`
	Packages     []string `toml:"packages" json:"packages"`
	// Extra are package repositories that are not Alpine's.
	Extra []Repository `toml:"extra_repositories" json:"extra_repositories"`
}

// Repository is a package repository and the public key that signs its index.
type Repository struct {
	URL     string `toml:"url" json:"url"`
	KeyFile string `toml:"key_file" json:"key_file"`
}
type Kernel struct {
	Flavour           string   `toml:"flavour" json:"flavour"`
	Version           string   `toml:"version" json:"version"`
	InitramfsFeatures []string `toml:"initramfs_features" json:"initramfs_features"`
}
type Boot struct {
	Mode string `toml:"mode" json:"mode"`
	// Loader is "grub" or "uki" on a disk, and "none" for a UKI image.
	Loader     string     `toml:"loader" json:"loader"`
	SecureBoot SecureBoot `toml:"secure_boot" json:"secure_boot"`
	// SerialConsole and VirtioConsole (hvc0, the console of systemd-vmspawn,
	// spawnah and libvirt's virtio console) default to on for a disk image.
	SerialConsole *bool `toml:"serial_console" json:"serial_console"`
	VirtioConsole *bool `toml:"virtio_console" json:"virtio_console"`
	// ConsoleAutologin logs root in on the enabled consoles without a
	// password; root's password is otherwise locked.
	ConsoleAutologin bool `toml:"console_autologin" json:"console_autologin"`
	// Persistence has a live ISO keep changes, on a partition, unless its boot
	// menu is told otherwise.
	Persistence bool `toml:"persistence" json:"persistence"`
}
type System struct {
	Hostname string `toml:"hostname" json:"hostname"`
	// HostnameDefault is set when Hostname is the image name, not configured.
	HostnameDefault bool   `toml:"-" json:"-"`
	Timezone        string `toml:"timezone" json:"timezone"`
	// GrowRoot grows the root partition and file system to fill the disk at
	// every boot.
	GrowRoot bool `toml:"grow_root" json:"grow_root"`
	// Physical makes a disk image for real hardware, such as a USB drive that
	// Alpine's setup-disk can install from.
	Physical bool `toml:"physical" json:"physical"`
	// ImportCredentials imports the systemd credentials a hypervisor passes
	// in SMBIOS (systemd-vmspawn, spawnah) at every boot; on by default for
	// disk images.
	ImportCredentials *bool `toml:"import_credentials" json:"import_credentials"`
}
type Network struct {
	Mode      string   `toml:"mode" json:"mode"`
	Interface string   `toml:"interface" json:"interface"`
	MAC       string   `toml:"mac" json:"mac,omitempty"`
	Address   string   `toml:"address" json:"address,omitempty"`
	Gateway   string   `toml:"gateway" json:"gateway,omitempty"`
	Address6  string   `toml:"address6" json:"address6,omitempty"` // IPv6, beside DHCP or a static IPv4 address, or alone
	Gateway6  string   `toml:"gateway6" json:"gateway6,omitempty"`
	DNS       []string `toml:"dns" json:"dns,omitempty"`
	WiFi      WiFi     `toml:"wifi" json:"wifi"`
}

// WiFi is the wireless network that Network.Interface joins, with WPA2 or WPA3.
type WiFi struct {
	SSID           string `toml:"ssid" json:"ssid"`
	PassphraseFile string `toml:"passphrase_file" json:"passphrase_file"`
	Country        string `toml:"country" json:"country"` // ISO 3166, for the radio's rules
}
type SSH struct {
	Enabled bool `toml:"enabled" json:"enabled"`
	Port    int  `toml:"port" json:"port"`
}
type User struct {
	Name                string   `toml:"name" json:"name"`
	UID                 int      `toml:"uid" json:"uid"`
	GID                 int      `toml:"gid" json:"gid"`
	Home                string   `toml:"home" json:"home"`
	Shell               string   `toml:"shell" json:"shell"`
	Groups              []string `toml:"groups" json:"groups"`
	AuthorizedKeysFiles []string `toml:"authorized_keys_files" json:"authorized_keys_files"`
}
type File struct {
	Source      *string `toml:"source" json:"source,omitempty"`
	Destination string  `toml:"destination" json:"destination"`
	Content     *string `toml:"content" json:"-"`
	Mode        string  `toml:"mode" json:"mode"`
	UID         int     `toml:"uid" json:"uid"`
	GID         int     `toml:"gid" json:"gid"`
	entry       int     // of files in the configuration, for errors
}
type Services struct {
	Boot    []string `toml:"boot" json:"boot"`
	Default []string `toml:"default" json:"default"`
}
type Hooks struct {
	Build          []string `toml:"build" json:"build"`
	TimeoutSeconds int      `toml:"timeout_seconds" json:"timeout_seconds"`
}
type FirstBoot struct {
	Scripts        []string `toml:"scripts" json:"scripts"`
	NeedsNetwork   bool     `toml:"needs_network" json:"needs_network"`
	TimeoutSeconds int      `toml:"timeout_seconds" json:"timeout_seconds"`
}

type Summary struct {
	Name                 string   `json:"name"`
	OutputDir            string   `json:"output_dir,omitempty"` // not in a manifest
	Format               string   `json:"format"`
	Size                 string   `json:"size"`
	Architecture         string   `json:"architecture"`
	AlpineBranch         string   `json:"alpine_branch"`
	Kernel               string   `json:"kernel,omitempty"`
	Boot                 string   `json:"boot,omitempty"`
	SecureBoot           bool     `json:"secure_boot,omitempty"`
	Packages             []string `json:"packages"`
	FileCount            int      `json:"file_count"`
	BuildHookCount       int      `json:"build_hook_count"`
	FirstBootScriptCount int      `json:"first_boot_script_count"`
}
type Diagnostic struct {
	Severity string `json:"severity"`
	Message  string `json:"message"`
}
type JSONResult struct {
	Valid          bool         `json:"valid"`
	Diagnostics    []Diagnostic `json:"diagnostics"`
	Effective      *Summary     `json:"effective,omitempty"`
	DeferredChecks []string     `json:"deferred_checks"`
}

var DeferredChecks = []string{"Alpine selector resolution", "repository and package availability", "kernel version availability", "host build requirements"}

// SecureBoot names the PEM key pair that signs the image's UKI.
type SecureBoot struct {
	Key         string `toml:"key" json:"key"`
	Certificate string `toml:"certificate" json:"certificate"`
}

// Cloud configures instance initialisation from cloud metadata.
type Cloud struct {
	// Init is "none", "tiny-cloud" (Alpine's small shell implementation) or
	// "cloud-init".
	Init string `toml:"init" json:"init"`
	// Providers are the tiny-cloud providers installed; with more than one,
	// tiny-cloud detects the cloud at boot.
	Providers []string `toml:"providers" json:"providers"`
}

// Podman has a machine start with containers.
type Podman struct {
	Images []string `toml:"images" json:"images"` // registry/name:tag, or @sha256:digest
	Kube   []string `toml:"kube" json:"kube"`     // files for podman kube play
}

// Container configures an OCI image (image.format = "oci").
type Container struct {
	Tag        string   `toml:"tag" json:"tag"` // the name is image.name
	Cmd        []string `toml:"cmd" json:"cmd"`
	Entrypoint []string `toml:"entrypoint" json:"entrypoint"`
	Env        []string `toml:"env" json:"env"` // KEY=value
	WorkingDir string   `toml:"working_dir" json:"working_dir"`
	User       string   `toml:"user" json:"user"` // user, uid or user:group
}
