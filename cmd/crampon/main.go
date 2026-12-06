package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"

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
	case "validate":
		return validate(args[1:], stdout, stderr)
	case "build":
		return build(args[1:], stdout, stderr)
	case "test":
		return test(args[1:], stderr)
	default:
		fmt.Fprintf(stderr, "crampon: unknown command %q\n", args[0])
		usage(stderr)
		return 2
	}
}

func validate(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("validate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	jsonOutput := fs.Bool("json", false, "write a machine-readable validation result")
	fs.Usage = func() { fmt.Fprintln(stderr, "usage: crampon validate [--json] [config]") }
	if err := fs.Parse(args); err != nil || fs.NArg() > 1 {
		if err == nil {
			fs.Usage()
		}
		return 2
	}
	path := "./image.toml"
	if fs.NArg() == 1 {
		path = fs.Arg(0)
	}
	cfg, err := config.Load(path)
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
	fs := flag.NewFlagSet("build", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprintln(stderr, "usage: crampon build [config]") }
	if err := fs.Parse(args); err != nil || fs.NArg() > 1 {
		if err == nil {
			fs.Usage()
		}
		return 2
	}
	path := "./image.toml"
	if fs.NArg() == 1 {
		path = fs.Arg(0)
	}
	cfg, err := config.Load(path)
	if err != nil {
		fmt.Fprintf(stderr, "configuration invalid: %v\n", err)
		return 2
	}
	config.WriteSummary(stderr, cfg)
	if err := preflight.Check(cfg); err != nil {
		fmt.Fprintf(stderr, "host requirements not met: %v\n", err)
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
	if err := buildrun.Run(ctx, cfg, buildrun.Options{Version: version, Stdout: stderr, Stderr: stderr}); err != nil {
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

func test(args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	fs.SetOutput(stderr)
	expect := fs.String("expect", "", "extended regular expression that must also appear on the serial console")
	timeout := fs.Int("timeout", 300, "seconds to wait for the boot")
	cidata := fs.String("cidata", "", "directory with user-data and meta-data to attach as a NoCloud seed")
	grow := fs.String("grow", "1G", "enlarge the disk copy by this much before booting (empty for not)")
	console := fs.String("console", "", "also save the serial console to this file")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: crampon test [--expect regex] [--timeout seconds] [--cidata dir] [--grow size] [--console file] [config | output-dir | image]")
	}
	if err := fs.Parse(args); err != nil || fs.NArg() > 1 || *timeout <= 0 {
		if err == nil {
			fs.Usage()
		}
		return 2
	}
	target := "./image.toml"
	if fs.NArg() == 1 {
		target = fs.Arg(0)
	}
	t, err := buildrun.ResolveTestTarget(target)
	if err != nil {
		fmt.Fprintf(stderr, "test: %v\n", err)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	err = buildrun.Test(ctx, t, buildrun.TestOptions{Expect: *expect, Timeout: *timeout, CIDATA: *cidata, Grow: *grow, Console: *console, Stderr: stderr})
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
	fmt.Fprintln(w, `Crampon builds Alpine VM images from declarative TOML.

Usage:
  crampon validate [--json] [config]
  crampon build [config]
  crampon test [--expect regex] [--cidata dir] [config | output-dir | image]
  crampon --version

Commands default to ./image.toml.`)
}
