package backend

import (
	"bytes"
	"encoding/binary"
	"encoding/pem"
	"testing"
)

func TestEnrolCertificate(t *testing.T) {
	const before = 72 // a firmware volume header
	store := append(make([]byte, before), authVariableStore...)
	store = binary.LittleEndian.AppendUint32(store, 4096)
	store = append(store, 0x5a, 0xfe, 0, 0, 0, 0, 0, 0)
	store = append(store, bytes.Repeat([]byte{0xff}, 4096-storeHeader+100)...)
	der := []byte("a certificate in DER")
	certificate := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))

	out, err := enrolCertificate(store, certificate)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != len(store) || !bytes.Equal(out[:before+storeHeader], store[:before+storeHeader]) {
		t.Fatal("the store's size or headers changed")
	}
	if n := bytes.Count(out, der); n != 3 {
		t.Fatalf("certificate enrolled %d times, want PK, KEK and db", n)
	}
	// every variable starts at a multiple of four bytes
	at := before + storeHeader
	for range 3 {
		if binary.LittleEndian.Uint16(out[at:]) != 0x55aa {
			t.Fatalf("no variable at %d", at)
		}
		at += variableHeader + int(binary.LittleEndian.Uint32(out[at+36:])+binary.LittleEndian.Uint32(out[at+40:]))
		at += -(at - before - storeHeader) & 3
	}
	if out[at] != 0xff {
		t.Fatal("more than three variables")
	}
	if _, err := enrolCertificate(out, certificate); err == nil {
		t.Fatal("enrolled over existing variables")
	}
	if _, err := enrolCertificate(store, "not PEM"); err == nil {
		t.Fatal("accepted a certificate that is not PEM")
	}
	if _, err := enrolCertificate(make([]byte, 100), certificate); err == nil {
		t.Fatal("accepted a file with no variable store")
	}
}
