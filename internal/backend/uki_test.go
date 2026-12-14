package backend

import (
	"bytes"
	"debug/pe"
	"encoding/binary"
	"strings"
	"testing"
)

// testStub is a PE32+ program with one section, 512-byte file alignment,
// 4096-byte section alignment and headers ending at headers.
func testStub(headers uint32) []byte {
	le := binary.LittleEndian
	stub := make([]byte, headers+0x200)
	copy(stub, "MZ")
	le.PutUint32(stub[0x3c:], 0x40)
	copy(stub[0x40:], "PE\x00\x00")
	coff, optional, table := 0x44, 0x58, 0x58+0xf0
	le.PutUint16(stub[coff:], 0x8664)
	le.PutUint16(stub[coff+2:], 1)
	le.PutUint16(stub[coff+16:], 0xf0)
	le.PutUint16(stub[optional:], 0x20b)
	le.PutUint32(stub[optional+32:], 0x1000)
	le.PutUint32(stub[optional+36:], 0x200)
	le.PutUint32(stub[optional+56:], 0x2000)
	le.PutUint32(stub[optional+60:], headers)
	le.PutUint32(stub[optional+64:], 0xdeadbeef)
	le.PutUint32(stub[optional+108:], 16)
	copy(stub[table:], ".text")
	le.PutUint32(stub[table+8:], 0x10)
	le.PutUint32(stub[table+12:], 0x1000)
	le.PutUint32(stub[table+16:], 0x200)
	le.PutUint32(stub[table+20:], headers)
	copy(stub[headers:], "stub code")
	return stub
}

func TestWriteUKI(t *testing.T) {
	kernel := bytes.Repeat([]byte("k"), 0x1234)
	var out bytes.Buffer
	err := writeUKI(&out, testStub(0x400), []ukiSection{
		{name: ".cmdline", data: strings.NewReader("console=hvc0")},
		{name: ".initrd", data: strings.NewReader("an initramfs")},
		{name: ".linux", data: bytes.NewReader(kernel)},
	})
	if err != nil {
		t.Fatal(err)
	}
	f, err := pe.NewFile(bytes.NewReader(out.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Sections) != 4 || out.Len()%0x200 != 0 {
		t.Fatalf("%d sections in %d bytes", len(f.Sections), out.Len())
	}
	text, err := f.Section(".text").Data()
	if err != nil || !bytes.HasPrefix(text, []byte("stub code")) {
		t.Fatalf("the stub's own section: %q, %v", text[:9], err)
	}
	// Each section follows the last in the file and in memory, aligned.
	want := map[string]struct {
		address uint32
		data    []byte
	}{".cmdline": {0x2000, []byte("console=hvc0")}, ".initrd": {0x3000, []byte("an initramfs")}, ".linux": {0x4000, kernel}}
	offset := uint32(0x600)
	for _, s := range f.Sections[1:] {
		w := want[s.Name]
		data, err := s.Data()
		if err != nil {
			t.Fatal(err)
		}
		if s.VirtualAddress != w.address || s.VirtualSize != uint32(len(w.data)) || s.Offset != offset || s.Size%0x200 != 0 ||
			!bytes.Equal(data[:len(w.data)], w.data) || s.Characteristics != peSectionFlags {
			t.Fatalf("%s: %+v", s.Name, s.SectionHeader)
		}
		offset += s.Size
	}
	opt := f.OptionalHeader.(*pe.OptionalHeader64)
	if opt.SizeOfImage != 0x6000 || opt.CheckSum != 0 {
		t.Fatalf("image size %#x, checksum %#x", opt.SizeOfImage, opt.CheckSum)
	}
}

func TestWriteUKIRejects(t *testing.T) {
	section := func(name string) ukiSection { return ukiSection{name: name, data: strings.NewReader("x")} }
	tests := map[string]struct {
		stub     []byte
		sections []ukiSection
	}{
		"not a program":         {[]byte("#!/bin/sh\n"), []ukiSection{section(".linux")}},
		"truncated":             {testStub(0x400)[:0x60], []ukiSection{section(".linux")}},
		"no room":               {testStub(0x200), []ukiSection{section(".a"), section(".b"), section(".c"), section(".d")}},
		"section exists":        {testStub(0x400), []ukiSection{section(".text")}},
		"long name":             {testStub(0x400), []ukiSection{section(".toolongname")}},
		"empty section":         {testStub(0x400), []ukiSection{{name: ".linux", data: strings.NewReader("")}}},
		"odd file alignment":    {func() []byte { s := testStub(0x400); s[0x58+36] = 0x01; return s }(), []ukiSection{section(".linux")}},
		"huge file alignment":   {func() []byte { s := testStub(0x400); s[0x58+39] = 0x40; return s }(), []ukiSection{section(".linux")}},
		"short optional header": {func() []byte { s := testStub(0x400); s[0x44+16] = 0x40; return s }(), []ukiSection{section(".linux")}},
		"32-bit optional":       {func() []byte { s := testStub(0x400); s[0x58] = 0x0b; s[0x59] = 0x01; return s }(), []ukiSection{section(".linux")}},
		"e_lfanew past file":    {func() []byte { s := testStub(0x400); s[0x3e] = 0xff; return s }(), []ukiSection{section(".linux")}},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			if err := writeUKI(&out, tc.stub, tc.sections); err == nil {
				t.Fatal("writeUKI succeeded")
			}
		})
	}
	// Three more headers fit the small stub exactly.
	var out bytes.Buffer
	if err := writeUKI(&out, testStub(0x200), []ukiSection{section(".a"), section(".b"), section(".c")}); err != nil {
		t.Fatal(err)
	}
}

func TestUKIMemory(t *testing.T) {
	const mib = 1 << 20
	for _, tc := range []struct{ unpacked, packed, want uint64 }{
		// The tmpfs root may fill half the memory.
		{150 * mib, 45 * mib, 428},
		// Content that barely compresses: the packed copies count for more.
		{100 * mib, 90 * mib, 408},
		{1, 1, 129},
	} {
		if got := ukiMemory(tc.unpacked, tc.packed); got != tc.want {
			t.Fatalf("ukiMemory(%d, %d) = %d, want %d", tc.unpacked, tc.packed, got, tc.want)
		}
	}
}
