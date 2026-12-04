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

	buildrun "github.com/defrostediceman/crampon/internal/build"
	"github.com/defrostediceman/crampon/internal/config"
	"github.com/defrostediceman/crampon/internal/preflight"
)

var (
	version         = "devel"
	backendRevision = "v0.13.4+crampon-v1-30008f99a5f6"
)

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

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
		result := config.JSONResult{Valid: err == nil}
		if err != nil {
			result.Diagnostics = []config.Diagnostic{{Severity: "error", Message: err.Error()}}
		} else {
			result.Effective = cfg.Summary()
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
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(signals)
	var signalCode atomic.Int32
	go func() {
		sig := <-signals
		if value, ok := sig.(syscall.Signal); ok {
			signalCode.Store(int32(128 + value))
		}
		cancel()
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

func usage(w io.Writer) {
	fmt.Fprintln(w, `Crampon builds Alpine VM images from declarative TOML.

Usage:
  crampon validate [--json] [config]
  crampon build [config]
  crampon --version

Both commands default to ./image.toml.`)
}
