package ntfs

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"

	"disk-recovery/internal/storage"
)

func listFixtureEntry(kind uint32, id uint16, file, firstVCN uint64) []byte {
	data := make([]byte, 32)
	le := binary.LittleEndian
	le.PutUint32(data[:4], kind)
	le.PutUint16(data[4:6], uint16(len(data)))
	le.PutUint64(data[8:16], firstVCN)
	le.PutUint64(data[16:24], file)
	le.PutUint16(data[24:26], id)
	return data
}

func TestResolveAttributeList(t *testing.T) {
	const base = 51 | uint64(7)<<48
	const extension = 60 | uint64(8)<<48
	newRecords := func() (Record, Record) {
		list := listFixtureEntry(0x80, 4, base, 0)
		list = append(list, listFixtureEntry(0x80, 0, extension, 1)...)
		list = append(list, listFixtureEntry(0x30, 6, extension, 0)...)
		r := Record{Sequence: 7, Flags: 1, Attributes: []Attribute{
			{Type: 0x10, ID: 1, Resident: true},
			{Type: 0x20, ID: 2, Resident: true, Value: list},
			{Type: 0x80, ID: 4, DataSize: 700, InitializedSize: 700, AllocatedSize: 1024, MappingPairs: []byte{0x11, 1, 2, 0}},
		}}
		e := Record{Sequence: 8, Flags: 1, Base: base, Attributes: []Attribute{
			{Type: 0x80, ID: 5, FirstVCN: 1, LastVCN: 1, MappingPairs: []byte{0x11, 1, 5, 0}},
			{Type: 0x30, ID: 6, Resident: true, Value: []byte("name")},
		}}
		return r, e
	}
	for _, tc := range []struct {
		name   string
		mutate func(*Record, *Record)
		want   string
	}{
		{"valid", func(*Record, *Record) {}, ""},
		{"stale extension", func(_ *Record, ext *Record) { ext.Sequence++ }, "stale"},
		{"wrong base", func(_ *Record, ext *Record) { ext.Base++ }, "not an active extension"},
		{"inactive extension", func(_ *Record, ext *Record) { ext.Flags = 0 }, "not an active extension"},
		{"out of bounds extension", func(base, _ *Record) { base.Attributes[1].Value[48] = 90 }, "outside initialized"},
		{"duplicate entries", func(base, _ *Record) {
			a := &base.Attributes[1]
			a.Value = append(a.Value, a.Value[:32]...)
		}, "duplicate"},
		{"recursive extension list", func(_ *Record, ext *Record) {
			ext.Attributes = append(ext.Attributes, Attribute{Type: 0x20, Resident: true})
		}, "recursive"},
		{"missing attribute", func(_ *Record, ext *Record) { ext.Attributes[1].ID++ }, "missing listed"},
		{"VCN gap", func(base, ext *Record) {
			base.Attributes[1].Value[40] = 2
			ext.Attributes[0].FirstVCN, ext.Attributes[0].LastVCN = 2, 2
		}, "discontinuous"},
		{"out of volume run", func(_ *Record, ext *Record) { ext.Attributes[0].MappingPairs[2] = 20 }, "exceeds the NTFS volume"},
		{"logical size exceeds coverage", func(base, _ *Record) { base.Attributes[2].DataSize = 1025 }, "logical size"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			record, ext := newRecords()
			tc.mutate(&record, &ext)
			m := MFT{count: 70, clusterSize: 512, volumeClusters: 20}
			var reads int
			got, err := m.resolveAttributes(51, record, func(n uint64) (Record, error) {
				if n != 60 {
					t.Fatalf("unexpected extension read for %d", n)
				}
				reads++
				return ext, nil
			})
			if tc.want != "" {
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("error = %v, expected %q", err, tc.want)
				}
				return
			}
			if err != nil || reads != 1 || len(got.Attributes) != 4 || got.Attributes[2].Type != 0x30 ||
				got.Attributes[0].DataSize != 700 || got.Attributes[1].FirstVCN != 1 || got.Attributes[3].Type != 0x10 {
				t.Fatalf("resolved record = %+v, %d extension reads, error %v", got, reads, err)
			}
		})
	}
}

func TestReadNonresidentAttributeList(t *testing.T) {
	list := listFixtureEntry(0x10, 4, 51|7<<48, 0)
	disk := make([]byte, 2048)
	copy(disk[1024:], list)
	view, err := storage.NewView(syntheticRunReader{bytes.NewReader(disk)}, 0, int64(len(disk)))
	if err != nil {
		t.Fatal(err)
	}
	m := MFT{volume: view, clusterSize: 512, volumeClusters: 4}
	a := Attribute{Type: 0x20, MappingPairs: []byte{0x11, 1, 2, 0}, DataSize: 32,
		InitializedSize: 32, AllocatedSize: 512}
	got, err := m.readAttributeList(a)
	if err != nil || !bytes.Equal(got, list) {
		t.Fatalf("list = %x, error %v", got, err)
	}
	a.MappingPairs = []byte{0x01, 1, 0}
	if _, err := m.readAttributeList(a); err == nil || !strings.Contains(err.Error(), "sparse") {
		t.Fatalf("sparse list error = %v", err)
	}
	a.InitializedSize--
	if _, err := m.readAttributeList(a); err == nil {
		t.Fatal("accepted uninitialized attribute list bytes")
	}
}

func TestOpenMFTRejectsAttributeListDuringBootstrap(t *testing.T) {
	raw := residentRecordFixture()
	binary.LittleEndian.PutUint32(raw[56:60], attributeListType)
	disk := make([]byte, 32*512)
	copy(disk[4*512:], raw)
	copy(disk[16*512:], raw)
	view, err := storage.NewView(syntheticRunReader{bytes.NewReader(disk)}, 0, int64(len(disk)))
	if err != nil {
		t.Fatal(err)
	}
	g := Geometry{SectorSize: 512, ClusterSize: 512, TotalSectors: 32, RecordSize: 1024, MFTCluster: 4, MirrorCluster: 16}
	if _, err := OpenMFT(view, g); err == nil || !strings.Contains(err.Error(), "bootstrapping MFT record 0 with an attribute list is unsupported") {
		t.Fatalf("bootstrap error = %v", err)
	}
}

func FuzzParseAttributeList(f *testing.F) {
	f.Add(listFixtureEntry(0x30, 1, 7|1<<48, 0))
	f.Add([]byte{0x20})
	f.Fuzz(func(t *testing.T, input []byte) {
		_, _ = parseAttributeList(input)
	})
}
