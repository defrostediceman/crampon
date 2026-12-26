package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	buildrun "github.com/defrostediceman/crampon/internal/build"
	drives "github.com/defrostediceman/crampon/internal/flash"
)

// flash writes an image to a USB drive or an SD card, once the user has typed
// the drive's name.
func flash(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	set := flag.NewFlagSet("flash", flag.ContinueOnError)
	set.SetOutput(stderr)
	yes := set.Bool("yes", false, "do not ask before erasing the drive, which must be named")
	overrides := setFlag(set)
	set.Usage = func() {
		fmt.Fprintln(stderr, "usage: crampon flash [--set table.key=value]... [[--yes] --drive name] [config | output-dir]")
	}
	drive := set.String("drive", "", "the drive to erase and write to, such as sdb")
	target, ok := parseTarget(set, args)
	if !ok {
		return 2
	}
	if *yes && *drive == "" {
		set.Usage()
		return 2
	}
	t, err := buildrun.ResolveTarget(target, *overrides)
	if err != nil {
		fmt.Fprintf(stderr, "flash: %v\n", err)
		return 2
	}
	if t.Format != "raw" {
		fmt.Fprintf(stderr, "flash: the image's format is %s: a drive needs image.format = \"raw\"\n", t.Format)
		return 2
	}
	disks := drives.Disks("/sys")
	if *drive != "" {
		disks = slices.DeleteFunc(disks, func(d drives.Disk) bool { return d.Name != filepath.Base(*drive) })
	}
	if len(disks) == 0 {
		fmt.Fprintln(stderr, "flash: no such USB drive or SD card; built-in disks are never offered")
		return 1
	}
	disk := disks[0]
	if !*yes {
		fmt.Fprintf(stdout, "Write %s to one of these, erasing everything on it:\n", t.Image)
		for _, d := range disks {
			fmt.Fprintf(stdout, "  %s\n", d)
		}
		fmt.Fprint(stdout, "Type the name of the drive to erase: ")
		line, _ := bufio.NewReader(stdin).ReadString('\n')
		i := slices.IndexFunc(disks, func(d drives.Disk) bool { return d.Name == strings.TrimSpace(line) })
		if i < 0 {
			fmt.Fprintln(stderr, "flash: not one of them; nothing was written")
			return 1
		}
		disk = disks[i]
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	same := func() bool { return slices.Contains(drives.Disks("/sys"), disk) }
	err = drives.Write(ctx, t.Image, t.SHA256, filepath.Join("/dev", disk.Name), same, func(what string, done, total int64) {
		fmt.Fprintf(stderr, "\r%-18s %3d%%", what, done*100/total) // the longest is 18
	})
	fmt.Fprintln(stderr)
	if errors.Is(err, fs.ErrPermission) {
		err = fmt.Errorf("%w: run it with sudo", err)
	}
	if err != nil {
		fmt.Fprintf(stderr, "flash: %v\n", err)
		if ctx.Err() != nil {
			return 130
		}
		return 1
	}
	fmt.Fprintf(stdout, "%s holds the image, and was read back to check. You can unplug it.\n", disk.Name)
	return 0
}
