package backend

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestParseSubordinate(t *testing.T) {
	data := "other:100000:65536\nlewis:200000:1000\nlewis:300000:65536\n1001:400000:70000\n"
	if got, err := parseSubordinate(strings.NewReader(data), "/etc/subuid", "lewis", 1000); err != nil || got != 300000 {
		t.Fatalf("by name: got %d, %v", got, err)
	}
	if got, err := parseSubordinate(strings.NewReader(data), "/etc/subuid", "nobody-here", 1001); err != nil || got != 400000 {
		t.Fatalf("by uid: got %d, %v", got, err)
	}
	if _, err := parseSubordinate(strings.NewReader(data), "/etc/subuid", "missing", 5); err == nil {
		t.Fatal("missing user was accepted")
	}
}

func TestPartitionLayout(t *testing.T) {
	if got := gptScript(512 << 20); got != "label: gpt\nname=efi,type=U,size=524288KiB,bootable\nname=system,type=L\n" {
		t.Fatalf("gptScript = %q", got)
	}
	out := []byte(`{"partitiontable":{"label":"gpt","sectorsize":512,"partitions":[{"node":"d1","start":2048,"size":1048576},{"node":"d2","start":1050624,"size":3143647}]}}`)
	layout, err := parseLayout(out)
	if err != nil {
		t.Fatal(err)
	}
	if p := layout.PartitionTable.Partitions[1]; layout.PartitionTable.SectorSize != 512 || p.Start != 1050624 || p.Size != 3143647 {
		t.Fatalf("unexpected layout: %+v", layout)
	}
	if _, err := parseLayout([]byte(`{"partitiontable":{"sectorsize":512,"partitions":[]}}`)); err == nil {
		t.Fatal("empty partition table accepted")
	}
}

func TestCopyIntoKeepsDiskSparse(t *testing.T) {
	d := t.TempDir()
	src, dst := filepath.Join(d, "src"), filepath.Join(d, "dst")
	payload := make([]byte, 3<<20)
	copy(payload[(2<<20)+5:], "data")
	if err := os.WriteFile(src, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := createSparse(dst, 8<<20); err != nil {
		t.Fatal(err)
	}
	if err := copyInto(dst, 1<<20, src); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got[1<<20:(1<<20)+len(payload)], payload) {
		t.Fatal("copied data differs")
	}
	var st syscall.Stat_t
	if err := syscall.Stat(dst, &st); err != nil {
		t.Fatal(err)
	}
	if st.Blocks*512 > 2<<20 {
		t.Fatalf("zero blocks were written: %d bytes allocated", st.Blocks*512)
	}
}

func TestInitfsFeaturesAndGRUBConfig(t *testing.T) {
	if got := strings.Join(initfsFeatures([]string{"virtio", "scsi", "ext4"}), " "); got != "base ext4 scsi virtio" {
		t.Fatalf("initfsFeatures = %q", got)
	}
	cfg := grubConfig("virt", "u-u-i-d", "modules=scsi,virtio console=ttyS0,115200")
	for _, want := range []string{"linux /vmlinuz-virt root=UUID=u-u-i-d modules=scsi,virtio console=ttyS0,115200\n", "initrd /initramfs-virt\n"} {
		if !strings.Contains(cfg, want) {
			t.Fatalf("grub.cfg lacks %q:\n%s", want, cfg)
		}
	}
}

func TestUnescapeMountPath(t *testing.T) {
	if got := unescapeMountPath(`/tmp/a\040b\134c`); got != `/tmp/a b\c` {
		t.Fatalf("got %q", got)
	}
}

func TestWaitAbortKillsAtOnce(t *testing.T) {
	cmd := exec.Command("/bin/sh", "-c", "trap '' TERM; while :; do sleep 0.1; done")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	abort := make(chan struct{})
	result := make(chan error, 1)
	go func() { result <- wait(ctx, cmd, abort) }()
	time.Sleep(100 * time.Millisecond)
	cancel()
	time.Sleep(100 * time.Millisecond)
	close(abort)
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "killed") {
			t.Fatalf("unexpected result: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("abort did not kill the helper")
	}
}
