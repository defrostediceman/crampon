package backend

import (
	"regexp"
	"strings"
	"testing"
)

func TestISOLabel(t *testing.T) {
	allowed := regexp.MustCompile(`^[A-Z0-9_]{10,32}$`)
	for name, prefix := range map[string]string{
		"rescue":                 "RESCUE_",
		"my-disk.v2":             "MY_DISK_V2_",
		strings.Repeat("a", 100): strings.Repeat("A", 23) + "_",
	} {
		if label := newISOLabel(name, [4]byte{1, 2, 3, 0xAB}); !allowed.MatchString(label) || label != prefix+"010203AB" {
			t.Errorf("%s: %q", name, label)
		}
	}
}

func TestISOGRUBConfig(t *testing.T) {
	for persistence, first := range map[bool]string{false: "set default=0\n", true: "set default=1\n"} {
		c := isoGRUBConfig(&Options{KernelArgs: "console=tty0", Persistence: persistence})
		if !strings.Contains(c, first) || strings.Count(c, "crampon.persistent") != 1 ||
			strings.Index(c, "crampon.persistent") < strings.LastIndex(c, "menuentry") {
			t.Errorf("persistence %t: %s", persistence, c)
		}
	}
}
