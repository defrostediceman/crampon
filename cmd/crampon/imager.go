package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"

	buildrun "github.com/defrostediceman/crampon/internal/build"
)

// imagerDevices are the models to choose from first; without any, Imager goes no
// further. The list's format:
// https://github.com/raspberrypi/rpi-imager/blob/main/doc/schema-notes.md
var imagerDevices = []map[string]any{
	{"name": "Raspberry Pi 5", "description": "5, 500 and Compute Module 5", "icon": "", "tags": []string{"pi5-64bit"}, "matching_type": "exclusive"},
	{"name": "Raspberry Pi 4", "description": "4 B, 400 and Compute Module 4", "icon": "", "tags": []string{"pi4-64bit"}, "matching_type": "exclusive"},
	{"name": "Raspberry Pi 3", "description": "3, Zero 2 W and Compute Module 3", "icon": "", "tags": []string{"pi3-64bit"}, "matching_type": "exclusive"},
}

// imager writes a list that shows a Raspberry Pi image in Raspberry Pi Imager.
func imager(args []string, stdout, stderr io.Writer) int {
	set := flag.NewFlagSet("imager", flag.ContinueOnError)
	set.SetOutput(stderr)
	link := set.String("url", "", "where people will download the image, or its compressed copy beside it")
	overrides := setFlag(set)
	set.Usage = func() {
		fmt.Fprintln(stderr, "usage: crampon imager [--set table.key=value]... [--url https://...] [config | output-dir]")
	}
	target, ok := parseTarget(set, args)
	if !ok {
		return 2
	}
	entry, err := imagerEntry(target, *link, *overrides)
	if err != nil {
		fmt.Fprintf(stderr, "imager: %v\n", err)
		return 2
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(map[string]any{
		"imager":  map[string]any{"devices": imagerDevices},
		"os_list": []any{entry},
	}); err != nil {
		fmt.Fprintf(stderr, "imager: %v\n", err)
		return 1
	}
	return 0
}

func imagerEntry(target, link string, overrides []string) (map[string]any, error) {
	t, err := buildrun.ResolveTarget(target, overrides)
	if err != nil {
		return nil, err
	}
	if !t.RaspberryPi || t.Format != "raw" {
		return nil, fmt.Errorf("%s is not a raw image for a Raspberry Pi", t.Image)
	}
	image, err := os.Stat(t.Image)
	if err != nil {
		return nil, err
	}
	download := image
	if link == "" {
		abs, err := filepath.Abs(t.Image)
		if err != nil {
			return nil, err
		}
		link = (&url.URL{Scheme: "file", Path: abs}).String()
	} else {
		u, err := url.Parse(link)
		if err != nil || u.Scheme != "https" || u.Host == "" {
			return nil, fmt.Errorf("--url: not an https:// address: %s", link)
		}
		file := path.Base(u.Path)
		if !strings.HasPrefix(file, filepath.Base(t.Image)) {
			return nil, fmt.Errorf("--url must end in %s, or its compressed copy such as %[1]s.xz", filepath.Base(t.Image))
		}
		if download, err = os.Stat(filepath.Join(filepath.Dir(t.Image), file)); err != nil {
			return nil, fmt.Errorf("--url: %w", err)
		}
	}
	return map[string]any{
		"name":                t.Name,
		"description":         "Alpine Linux " + strings.TrimPrefix(t.Branch, "v") + ", built with Crampon",
		"url":                 link,
		"extract_size":        image.Size(),
		"extract_sha256":      t.SHA256,
		"image_download_size": download.Size(),
		"release_date":        t.BuiltAt.Format("2006-01-02"),
		"devices":             []string{"pi5-64bit", "pi4-64bit", "pi3-64bit"},
		"init_format":         "none",
		"icon":                "",
	}, nil
}
