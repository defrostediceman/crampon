package backend

import (
	"bytes"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"unicode/utf16"
)

// GUIDs as UEFI stores them.
var (
	authVariableStore = []byte{0x78, 0x2c, 0xf3, 0xaa, 0x7b, 0x94, 0x9a, 0x43, 0xa1, 0x80, 0x2e, 0x14, 0x4e, 0xc3, 0x77, 0x92}
	globalVariable    = []byte{0x61, 0xdf, 0xe4, 0x8b, 0xca, 0x93, 0xd2, 0x11, 0xaa, 0x0d, 0x00, 0xe0, 0x98, 0x03, 0x2b, 0x8c}
	imageSecurity     = []byte{0xcb, 0xb2, 0x19, 0xd7, 0x3a, 0x3d, 0x96, 0x45, 0xa3, 0xbc, 0xda, 0xd0, 0x0e, 0x67, 0x65, 0x6f}
	x509Certificate   = []byte{0xa1, 0x59, 0xc0, 0xa5, 0xe4, 0x94, 0xa7, 0x4a, 0x87, 0xb5, 0xab, 0x15, 0x5c, 0x2b, 0xf0, 0x72}
	signatureOwner    = []byte("crampon-testing!") // any GUID
)

const (
	storeHeader    = 28 // VARIABLE_STORE_HEADER
	variableHeader = 60 // AUTHENTICATED_VARIABLE_HEADER
)

// enrolCertificate returns the empty variable store of QEMU's firmware with
// the PEM certificate as its platform key, key exchange key and only trusted
// signer. A platform key puts the firmware in user mode, where it enforces
// Secure Boot.
func enrolCertificate(vars []byte, certificate string) ([]byte, error) {
	block, _ := pem.Decode([]byte(certificate))
	if block == nil || block.Type != "CERTIFICATE" {
		return nil, errors.New("the Secure Boot certificate is not PEM")
	}
	le := binary.LittleEndian
	list := bytes.Clone(x509Certificate) // EFI_SIGNATURE_LIST
	list = le.AppendUint32(list, uint32(28+16+len(block.Bytes)))
	list = le.AppendUint32(list, 0)
	list = le.AppendUint32(list, uint32(16+len(block.Bytes)))
	list = append(append(list, signatureOwner...), block.Bytes...)

	start := bytes.Index(vars, authVariableStore)
	if start < 0 || start+storeHeader > len(vars) {
		return nil, errors.New("the firmware's variable store is not an authenticated one")
	}
	size := int(le.Uint32(vars[start+16:]))
	if size < storeHeader || start+size > len(vars) {
		return nil, errors.New("the firmware's variable store has an invalid size")
	}
	var data []byte
	for _, v := range []struct {
		name   string
		vendor []byte
	}{{"PK", globalVariable}, {"KEK", globalVariable}, {"db", imageSecurity}} {
		var name []byte
		for _, u := range utf16.Encode([]rune(v.name + "\x00")) {
			name = le.AppendUint16(name, u)
		}
		h := make([]byte, variableHeader)
		le.PutUint16(h, 0x55aa)
		h[2] = 0x3f                            // added
		le.PutUint32(h[4:], 0x27)              // non-volatile, boot and runtime, authenticated by time
		copy(h[16:], []byte{0xea, 0x07, 1, 1}) // set on 2026-01-01
		le.PutUint32(h[36:], uint32(len(name)))
		le.PutUint32(h[40:], uint32(len(list)))
		copy(h[44:], v.vendor)
		data = append(append(append(data, h...), name...), list...)
		for len(data)%4 != 0 {
			data = append(data, 0xff)
		}
	}
	free := vars[start+storeHeader : start+size]
	if len(data) > len(free) || len(bytes.Trim(free[:len(data)], "\xff")) != 0 {
		return nil, errors.New("the firmware's variable store has no room for the certificate")
	}
	out := bytes.Clone(vars)
	copy(out[start+storeHeader:], data)
	return out, nil
}
