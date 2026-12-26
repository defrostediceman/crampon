package flash

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestDisksLeavesOutBuiltInDisks(t *testing.T) {
	sys := t.TempDir()
	disk := func(name, path string, files map[string]string) {
		dir := filepath.Join(sys, "devices", path, "block", name)
		if err := os.MkdirAll(filepath.Join(dir, "device"), 0o755); err != nil {
			t.Fatal(err)
		}
		for f, content := range files {
			if err := os.WriteFile(filepath.Join(dir, f), []byte(content+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		_ = os.MkdirAll(filepath.Join(sys, "block"), 0o755)
		if err := os.Symlink(dir, filepath.Join(sys, "block", name)); err != nil {
			t.Fatal(err)
		}
	}
	disk("sda", "pci0/ata1", map[string]string{"removable": "0", "size": "1000"})
	disk("nvme0n1", "pci0/nvme", map[string]string{"removable": "0", "size": "1000"})
	disk("mmcblk0", "mmc0", map[string]string{"removable": "0", "size": "1000", "device/type": "MMC"})
	disk("sr0", "pci0/ata2", map[string]string{"removable": "1", "size": "1000"})
	disk("sdb", "pci0/usb1", map[string]string{"removable": "0", "size": "2000", "device/vendor": "Acme", "device/model": "Disk", "diskseq": "7"})
	disk("sdf", "pci0/ata2", map[string]string{"removable": "1", "size": "1000"}) // as Linux 6.9 reports some
	disk("sdc", "pseudo", map[string]string{"removable": "1", "size": "3000", "device/model": "Stick"})
	disk("sdd", "pci0/usb2", map[string]string{"removable": "1", "size": "0"}) // an empty card reader
	disk("sde", "pci0/usb3", map[string]string{"removable": "1", "size": "3000", "ro": "1"})
	disk("mmcblk1", "mmc1", map[string]string{"removable": "0", "size": "4000", "device/type": "SD", "device/name": "SD\x1b32G"})
	want := []Disk{{"mmcblk1", "SD card SD32G", 4000 * 512, ""}, {"sdb", "Acme Disk", 2000 * 512, "7"}, {"sdc", "Stick", 3000 * 512, ""}}
	if disks := Disks(sys); !slices.Equal(disks, want) {
		t.Errorf("got %v, want %v", disks, want)
	}
}

func TestWriteRefusesASmallerDrive(t *testing.T) {
	dir := t.TempDir()
	image, drive := filepath.Join(dir, "disk.raw"), filepath.Join(dir, "drive")
	for path, content := range map[string]string{image: "image", drive: "old"} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	err := Write(context.Background(), image, "", drive, func() bool { return true }, func(string, int64, int64) {})
	if err == nil || !strings.Contains(err.Error(), "holds 3 bytes") {
		t.Fatalf("got %v", err)
	}
	if b, _ := os.ReadFile(drive); string(b) != "old" {
		t.Fatalf("the drive changed to %q", b)
	}
}
