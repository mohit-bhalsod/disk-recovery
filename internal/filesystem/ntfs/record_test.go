package ntfs

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func residentRecordFixture() []byte {
	b := make([]byte, 1024)
	copy(b, "FILE")
	le := binary.LittleEndian
	le.PutUint16(b[4:], 48)
	le.PutUint16(b[6:], 3)
	le.PutUint16(b[16:], 9)
	le.PutUint16(b[20:], 56)
	le.PutUint16(b[22:], 1)
	le.PutUint32(b[24:], 532)
	le.PutUint32(b[28:], 1024)
	le.PutUint16(b[48:], 0xbeef)
	le.PutUint16(b[50:], 'x'|('y'<<8))
	le.PutUint16(b[510:], 0xbeef)
	le.PutUint16(b[1022:], 0xbeef)
	a := b[56:]
	le.PutUint32(a, 0x80)
	le.PutUint32(a[4:], 472)
	le.PutUint32(a[16:], 448)
	le.PutUint16(a[20:], 24)
	le.PutUint32(b[528:], 0xffffffff)
	return b
}

func TestParseRecordRestoresTrailers(t *testing.T) {
	raw := residentRecordFixture()
	original := bytes.Clone(raw)
	r, err := ParseRecord(raw, 4096)
	if err != nil || len(r.Attributes) != 1 || r.Sequence != 9 ||
		string(r.Attributes[0].Value[430:432]) != "xy" || !bytes.Equal(raw, original) {
		t.Fatalf("ParseRecord: %+v, %v", r, err)
	}
}

func TestParseRecordRejectsMalformedRecords(t *testing.T) {
	for _, tc := range []struct {
		name string
		at   int
		b    byte
	}{
		{"bad second trailer", 1022, 0},
		{"short update sequence", 6, 2},
		{"overlapping update sequence", 4, 56},
		{"invalid attribute length", 60, 0xff},
		{"invalid resident value length", 74, 0xff},
		{"invalid form", 64, 2},
		{"missing end marker", 528, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := residentRecordFixture()
			raw[tc.at] = tc.b
			if _, err := ParseRecord(raw, 512); err == nil {
				t.Fatal("accepted malformed record")
			}
		})
	}
}

func TestDecodeFileName(t *testing.T) {
	b := make([]byte, 70)
	b[64], b[65] = 2, 1
	le := binary.LittleEndian
	const parent = 8<<48 | 5
	le.PutUint64(b, parent)
	le.PutUint16(b[66:], 0xd83d)
	le.PutUint16(b[68:], 0xde00)
	name, err := DecodeFileName(b)
	if err != nil || name.Name != "😀" || name.Parent != parent || name.Namespace != 1 {
		t.Fatalf("DecodeFileName: %+v, %v", name, err)
	}
	le.PutUint16(b[68:], 'x')
	if _, err := DecodeFileName(b); err == nil {
		t.Fatal("accepted unpaired surrogate")
	}
}

func FuzzParseRecord(f *testing.F) {
	f.Add(residentRecordFixture())
	f.Fuzz(func(t *testing.T, b []byte) {
		_, _ = ParseRecord(b, 512)
	})
}
