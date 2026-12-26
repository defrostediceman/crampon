package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"syscall"

	"golang.org/x/mod/semver"

	"github.com/defrostediceman/crampon/internal/backend"
	buildrun "github.com/defrostediceman/crampon/internal/build"
	"github.com/defrostediceman/crampon/internal/config"
	"github.com/defrostediceman/crampon/internal/preflight"
	upstream "github.com/defrostediceman/crampon/third_party/alpine-make-vm-image"
)

var version = "devel"

const backendRevision = "native, following alpine-make-vm-image " + upstream.Tag

func main() {
	// The image backend re-executes this binary inside its namespaces.
	if len(os.Args) > 1 && os.Args[1] == backend.HelperCommand {
		os.Exit(backend.HelperMain(os.Args[2:]))
	}
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		usage(stdout)
		return 0
	}
	switch args[0] {
	case "-h", "--help", "help":
		usage(stdout)
		return 0
	case "-V", "--version":
		fmt.Fprintf(stdout, "crampon %s (schema 1, backend %s)\n", version, backendRevision)
		return 0
	case "new":
		return newConfig(args[1:], os.Stdin, stdout, stderr)
	case "validate":
		return validate(args[1:], stdout, stderr)
	case "build":
		return build(args[1:], stdout, stderr)
	case "test":
		return test(args[1:], stdout, stderr)
	case "flash":
		return flash(args[1:], os.Stdin, stdout, stderr)
	case "imager":
		return imager(args[1:], stdout, stderr)
	case "update":
		return update(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "crampon: unknown command %q\n", args[0])
		usage(stderr)
		return 2
	}
}

func validate(args []string, stdout, stderr io.Writer) int {
	fs := newFlags("validate", "[--json] [--set table.key=value]... [config]", stderr)
	jsonOutput := fs.Bool("json", false, "write a machine-readable validation result")
	overrides := setFlag(fs)
	path, code, ok := parseTarget(fs, args, stdout)
	if !ok {
		return code
	}
	cfg, err := config.LoadWith(path, *overrides)
	if *jsonOutput {
		result := config.JSONResult{Valid: err == nil, Diagnostics: []config.Diagnostic{}, DeferredChecks: []string{}}
		if err != nil {
			for _, e := range splitErrors(err) {
				result.Diagnostics = append(result.Diagnostics, config.Diagnostic{Severity: "error", Message: e.Error()})
			}
		} else {
			summary := cfg.Summary()
			result.Effective = &summary
			result.DeferredChecks = config.DeferredChecks
		}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if encodeErr := enc.Encode(result); encodeErr != nil {
			fmt.Fprintln(stderr, encodeErr)
			return 1
		}
		if err != nil {
			return 2
		}
		return 0
	}
	if err != nil {
		fmt.Fprintf(stderr, "configuration invalid: %v\n", err)
		return 2
	}
	fmt.Fprintln(stdout, "configuration valid")
	config.WriteSummary(stdout, cfg)
	return 0
}

func build(args []string, stdout, stderr io.Writer) int {
	fs := newFlags("build", "[--container [--runtime podman|docker] [--image ref]] [--no-cache] [--set table.key=value]... [config]", stderr)
	noCache := fs.Bool("no-cache", false, "do not reuse or keep downloaded packages")
	container := fs.Bool("container", false, "run the build in Crampon's container image")
	runtime := fs.String("runtime", "", "container runtime: podman or docker (default: auto-detect)")
	image := fs.String("image", "", "container image to build in (default: this release's)")
	overrides := setFlag(fs)
	path, code, ok := parseTarget(fs, args, stdout)
	if !ok {
		return code
	}
	if (*runtime != "" || *image != "") && !*container {
		fs.Usage()
		return 2
	}
	cfg, err := config.LoadWith(path, *overrides)
	if err != nil {
		fmt.Fprintf(stderr, "configuration invalid: %v\n", err)
		return 2
	}
	config.WriteSummary(stderr, cfg)
	if *container {
		return containerBuild(cfg, *runtime, *image, *noCache, *overrides, stdout, stderr)
	}
	if err := preflight.Check(cfg); err != nil {
		fmt.Fprintf(stderr, "cannot build: %v\n", err)
		return 3
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	// Stop delivery before closing, so the signal package never sends on a closed channel.
	defer func() { signal.Stop(signals); close(signals) }()
	var signalCode atomic.Int32
	go func() {
		sig, ok := <-signals
		if !ok {
			return
		}
		if value, ok := sig.(syscall.Signal); ok {
			signalCode.Store(int32(128 + value))
		}
		// A second signal gets its default action and ends crampon at once;
		// the backend notices crampon has gone and stops the build itself.
		signal.Stop(signals)
		cancel()
		fmt.Fprintln(stderr, "interrupted: stopping the build (signal again to exit now)")
	}()
	opts := buildrun.Options{Version: version, Stderr: stderr}
	if !*noCache {
		opts.CacheDir = packageCache(stderr)
	}
	if err := buildrun.Run(ctx, cfg, opts); err != nil {
		if errors.Is(err, context.Canceled) {
			if code := signalCode.Load(); code != 0 {
				return int(code)
			}
		}
		fmt.Fprintf(stderr, "build failed: %v\n", err)
		return 1
	}
	return 0
}

// releaseVersion is a SemVer release tag, as the shared verify-tag action and
// the action accept it. sourceVersion is what git describe adds to one for a
// build that is not of the tag itself.
var (
	releaseVersion = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$`)
	sourceVersion  = regexp.MustCompile(`(-[0-9]+-g[0-9a-f]+|-dirty)$`)
)

// releaseTag reports whether v is a release tag.
func releaseTag(v string) bool { return releaseVersion.MatchString(v) && semver.IsValid(v) }

// isRelease reports whether v is the version of a published release.
func isRelease(v string) bool { return releaseTag(v) && !sourceVersion.MatchString(v) }

func containerBuild(cfg *config.Config, requestedRuntime, image string, noCache bool, overrides []string, stdout, stderr io.Writer) int {
	runtime, kind, err := findContainerRuntime(requestedRuntime)
	if err != nil {
		fmt.Fprintf(stderr, "container build: %v\n", err)
		return 3
	}
	if image == "" {
		image = containerImage(version)
	}
	if err := os.MkdirAll(filepath.Dir(cfg.Image.OutputDir), 0o755); err != nil {
		fmt.Fprintf(stderr, "container build: create output parent: %v\n", err)
		return 1
	}
	args := containerBuildArgs(cfg, image, noCache, overrides)
	fmt.Fprintf(stderr, "running build with %s (%s)\n", kind, image)
	return runForwardingSignals(exec.Command(runtime, args...), stdout, stderr)
}

// runForwardingSignals runs the container runtime's client and passes each
// SIGINT, SIGTERM, SIGHUP and SIGQUIT on to it, which the client proxies to
// the build in the container. The client gets its own process group, so a
// terminal's Ctrl-C reaches it once, through here, rather than twice; it
// writes through pipes, as a background group may not write to the terminal.
func runForwardingSignals(cmd *exec.Cmd, stdout, stderr io.Writer) int {
	cmd.Stdout, cmd.Stderr = struct{ io.Writer }{stdout}, struct{ io.Writer }{stderr}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT)
	defer signal.Stop(signals)
	if err := cmd.Start(); err != nil {
		fmt.Fprintf(stderr, "container build: %v\n", err)
		return 1
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	code := 0
	for {
		select {
		case sig := <-signals:
			if code == 0 {
				code = 128 + int(sig.(syscall.Signal))
			}
			_ = cmd.Process.Signal(sig)
		case err := <-done:
			var exit *exec.ExitError
			switch {
			case err == nil:
				return 0
			case !errors.As(err, &exit):
				fmt.Fprintf(stderr, "container build: %v\n", err)
				return 1
			case exit.ExitCode() >= 0:
				return exit.ExitCode()
			case code != 0:
				return code
			}
			status := exit.Sys().(syscall.WaitStatus)
			fmt.Fprintf(stderr, "container build: the runtime's client was killed (%v)\n", status.Signal())
			return 128 + int(status.Signal())
		}
	}
}

func containerImage(v string) string {
	if isRelease(v) {
		return "ghcr.io/defrostediceman/crampon:" + v
	}
	return "crampon:dev"
}

func findContainerRuntime(requested string) (string, string, error) {
	names := []string{"podman", "docker"}
	if requested != "" {
		names = []string{requested}
	}
	for _, name := range names {
		if name != "podman" && name != "docker" {
			return "", "", fmt.Errorf("unsupported runtime %q", name)
		}
		if path, err := exec.LookPath(name); err == nil {
			return path, name, nil
		}
	}
	if requested != "" {
		return "", "", fmt.Errorf("%s is not installed", requested)
	}
	return "", "", errors.New("podman or docker is required")
}

func containerBuildArgs(cfg *config.Config, image string, noCache bool, overrides []string) []string {
	args := []string{"run", "--rm", "--privileged", "--workdir", cfg.SourceDir}
	for _, root := range containerBindRoots(cfg.SourceDir, filepath.Dir(cfg.Image.OutputDir)) {
		// No SELinux relabelling: a privileged container reads any label.
		args = append(args, "--volume", root+":"+root)
	}
	if !noCache {
		args = append(args, "--volume", "crampon-cache:/root/.cache/crampon")
	}
	args = append(args, image, "build")
	if noCache {
		args = append(args, "--no-cache")
	}
	for _, override := range overrides {
		args = append(args, "--set", override)
	}
	return append(args, cfg.SourcePath)
}

func containerBindRoots(source, output string) []string {
	source, output = filepath.Clean(source), filepath.Clean(output)
	if pathWithin(source, output) {
		return []string{source}
	}
	if pathWithin(output, source) {
		return []string{output}
	}
	return []string{source, output}
}

func pathWithin(parent, path string) bool {
	rel, err := filepath.Rel(parent, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// packageCache returns where downloaded packages are kept between builds
// ($XDG_CACHE_HOME/crampon/apk, normally ~/.cache/crampon/apk), or "" when
// there is no cache directory.
func packageCache(stderr io.Writer) string {
	dir, err := os.UserCacheDir()
	if err != nil {
		fmt.Fprintf(stderr, "warning: not caching packages: %v\n", err)
		return ""
	}
	return filepath.Join(dir, "crampon", "apk")
}

// newFlags makes a command's flags, with a usage that describes them.
func newFlags(command, synopsis string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet(command, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "usage: crampon %s\n", strings.TrimSpace(command+" "+synopsis))
		fs.PrintDefaults()
	}
	return fs
}

// parseArgs parses flags before and after the arguments, so
// "crampon test image.toml --expect x" works, and returns the arguments.
func parseArgs(fs *flag.FlagSet, args []string) ([]string, error) {
	var rest []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if n := len(args) - fs.NArg(); n > 0 && args[n-1] == "--" {
			return append(rest, fs.Args()...), nil
		}
		if fs.NArg() == 0 {
			return rest, nil
		}
		rest = append(rest, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

// parseCommand parses a command's flags and returns its arguments, of which
// there may be up to most. If the command is not to run, it returns the exit
// code: --help prints the usage to stdout and succeeds.
func parseCommand(fs *flag.FlagSet, args []string, most int, stdout io.Writer) (rest []string, code int, ok bool) {
	usage := fs.Usage
	fs.Usage = func() {} // until it is known where it goes
	rest, err := parseArgs(fs, args)
	fs.Usage = usage
	switch {
	case errors.Is(err, flag.ErrHelp):
		fs.SetOutput(stdout)
	case err != nil:
		code = 2
	case len(rest) > most:
		fmt.Fprintf(fs.Output(), "unexpected argument %q\n", rest[most])
		code = 2
	default:
		return rest, 0, true
	}
	fs.Usage()
	return nil, code, false
}

// parseTarget is parseCommand for a command whose one argument is a
// configuration, or its output.
func parseTarget(fs *flag.FlagSet, args []string, stdout io.Writer) (target string, code int, ok bool) {
	rest, code, ok := parseCommand(fs, args, 1, stdout)
	if len(rest) == 0 {
		return "./image.toml", code, ok
	}
	return rest[0], code, ok
}

// setFlag adds the repeatable --set table.key=value flag.
func setFlag(fs *flag.FlagSet) *[]string {
	var overrides []string
	fs.Func("set", "override a configuration value, as `table.key=value` (repeatable)", func(v string) error {
		overrides = append(overrides, v)
		return nil
	})
	return &overrides
}

func test(args []string, stdout, stderr io.Writer) int {
	fs := newFlags("test", "[--no-cache] [--set table.key=value]... [--expect regex] [--timeout seconds] [--cidata dir] [config | output-dir]", stderr)
	expect := fs.String("expect", "", "regular expression that must also appear on the console, or in an OCI image's output")
	timeout := fs.Int("timeout", 300, "`seconds` to wait for the boot")
	cidata := fs.String("cidata", "", "`directory` with user-data and meta-data to attach as a NoCloud seed")
	noCache := fs.Bool("no-cache", false, "do not reuse or keep downloaded packages")
	overrides := setFlag(fs)
	target, code, ok := parseTarget(fs, args, stdout)
	if !ok {
		return code
	}
	if *timeout <= 0 {
		fs.Usage()
		return 2
	}
	t, err := buildrun.ResolveTestTarget(target, *overrides)
	if err != nil {
		fmt.Fprintf(stderr, "test: %v\n", err)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	o := backend.TestOptions{Expect: *expect, Timeout: *timeout, CIDATA: *cidata}
	if !*noCache {
		o.Cache = packageCache(stderr)
	}
	err = buildrun.Test(ctx, t, o, stderr)
	if err != nil {
		if ctx.Err() != nil {
			return 130
		}
		fmt.Fprintf(stderr, "test failed: %v\n", err)
		return 1
	}
	return 0
}

// splitErrors returns the individual errors of an errors.Join result.
func splitErrors(err error) []error {
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		return joined.Unwrap()
	}
	return []error{err}
}

func usage(w io.Writer) {
	fmt.Fprintln(w, `Crampon builds Alpine Linux images from one TOML file: disks for virtual
machines, USB drives, live ISOs, Raspberry Pi SD cards and containers.

Usage: crampon COMMAND [options] [config]

Commands:
  new       answer a few questions to write a configuration
  validate  check a configuration
  build     build its image
  test      boot the image in a VM, or run a container image, to check it
  flash     write the image to a USB drive or an SD card
  imager    write a list that shows the image in Raspberry Pi Imager
  update    replace crampon with its latest release

The configuration is ./image.toml unless you name another.
crampon COMMAND --help shows a command's options, and crampon --version the
version.`)
}
