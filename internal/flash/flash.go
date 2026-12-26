// Package flash writes a disk image to a USB drive or an SD card.
package flash

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/sys/unix"
)

// Disk is a drive that an image can be written to.
type Disk struct {
	Name, Model string
	Size        int64
	seq         string // changes when another drive takes the name
}

func (d Disk) String() string {
	return fmt.Sprintf("%s  %.1f GB  %s", d.Name, float64(d.Size)/1e9, d.Model)
}

// Disks lists the USB drives and SD cards in sys (/sys), never a machine's
// built-in disks.
func Disks(sys string) []Disk {
	dirs, _ := filepath.Glob(filepath.Join(sys, "block", "*"))
	var disks []Disk
	for _, dir := range dirs {
		read := func(name string) string {
			b, _ := os.ReadFile(filepath.Join(dir, name))
			return strings.TrimSpace(strings.Map(func(r rune) rune {
				if !unicode.IsPrint(r) {
					return -1
				}
				return r
			}, string(b)))
		}
		target, err := filepath.EvalSymlinks(dir)
		if err != nil {
			continue
		}
		name := filepath.Base(dir)
		usb := strings.HasPrefix(name, "sd") && (read("removable") == "1" || strings.Contains(target, "/usb")) &&
			!strings.Contains(target, "/ata") // some kernels call those removable
		card := strings.HasPrefix(name, "mmcblk") && read("device/type") == "SD"
		sectors, _ := strconv.ParseInt(read("size"), 10, 64) // of 512 bytes, always
		if (!usb && !card) || sectors == 0 || read("ro") == "1" {
			continue
		}
		model := strings.TrimSpace(read("device/vendor") + " " + read("device/model"))
		if card {
			model = "SD card " + read("device/name")
		}
		disks = append(disks, Disk{Name: name, Model: model, Size: sectors * 512, seq: read("diskseq")})
	}
	return disks
}

// syncEvery bounds the data waiting to be written, so that progress is true.
const syncEvery = 64 << 20

// Write writes the image to the device and reads it back. sum is the image's
// SHA-256. same reports whether device is still the drive that was chosen.
func Write(ctx context.Context, image, sum, device string, same func() bool, progress func(what string, done, total int64)) error {
	// not through a symbolic link, and without waiting for a pipe
	in, err := os.OpenFile(image, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", image)
	}
	check := func(r io.ReadSeeker, what string) (bool, error) {
		if _, err := r.Seek(0, io.SeekStart); err != nil {
			return false, err
		}
		h := sha256.New()
		err := pass(ctx, h, r, info.Size(), func(done int64) error {
			progress(what, done, info.Size())
			return nil
		})
		return hex.EncodeToString(h.Sum(nil)) == sum, err
	}
	// The kernel refuses O_EXCL while anything uses the drive: a mounted
	// partition, swap or an unlocked LUKS container.
	out, err := os.OpenFile(device, os.O_RDWR|unix.O_EXCL, 0)
	if errors.Is(err, unix.EBUSY) {
		return fmt.Errorf("%s is in use: unmount its partitions first", device)
	} else if err != nil {
		return err
	}
	defer out.Close()
	size, err := out.Seek(0, io.SeekEnd)
	if err != nil {
		return err
	}
	if size < info.Size() {
		return fmt.Errorf("%s holds %d bytes, and the image is %d", device, size, info.Size())
	}
	// Now that it is open, another drive cannot take its place.
	if !same() {
		return fmt.Errorf("%s is another drive now: nothing was written", device)
	}
	// Forgets what the kernel remembers of the drive. Not every user who may
	// write to it may do this, so it comes first too.
	flush := func() error { return unix.IoctlSetInt(int(out.Fd()), unix.BLKFLSBUF, 0) }
	if err := flush(); err != nil {
		return fmt.Errorf("%s: %w", device, err)
	}
	if ok, err := check(in, "checking the image"); err != nil {
		return err
	} else if !ok {
		return errors.New("the image is not the one its manifest.json describes: nothing was written")
	}
	for _, f := range []io.Seeker{in, out} {
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return err
		}
	}
	if err := pass(ctx, out, in, info.Size(), func(done int64) error {
		progress("writing", done, info.Size())
		return out.Sync()
	}); err != nil {
		return fmt.Errorf("write %s, which now holds part of the image: %w", device, err)
	}
	if err := flush(); err != nil {
		return fmt.Errorf("check %s: %w", device, err)
	}
	if ok, err := check(out, "checking the drive"); err != nil {
		return fmt.Errorf("check %s: %w", device, err)
	} else if !ok {
		return fmt.Errorf("%s does not hold what was written to it: the drive is faulty, or smaller than it says", device)
	}
	// So that the new partitions appear. It is only a convenience.
	_ = unix.IoctlSetInt(int(out.Fd()), unix.BLKRRPART, 0)
	return nil
}

// pass copies size bytes, stopping when ctx ends.
func pass(ctx context.Context, w io.Writer, r io.Reader, size int64, each func(done int64) error) error {
	buf := make([]byte, 4<<20)
	for done := int64(0); done < size; {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := io.CopyBuffer(struct{ io.Writer }{w}, io.LimitReader(r, min(syncEvery, size-done)), buf)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrUnexpectedEOF
		}
		done += n
		if err := each(done); err != nil {
			return err
		}
	}
	return nil
}
