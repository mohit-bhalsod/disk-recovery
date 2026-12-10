package ntfs

import (
	"bytes"
	"testing"

	"disk-recovery/internal/storage"
)

func TestFileDataFragmentedSparseAndUninitialized(t *testing.T) {
	const cluster = 512
	disk := make([]byte, 8*cluster)
	copy(disk[2*cluster:], bytes.Repeat([]byte{'A'}, cluster))
	copy(disk[5*cluster:], bytes.Repeat([]byte{'B'}, cluster))
	view, err := storage.NewView(syntheticRunReader{bytes.NewReader(disk)}, 0, int64(len(disk)))
	if err != nil {
		t.Fatal(err)
	}
	mft := MFT{volume: view, clusterSize: cluster, volumeClusters: 8}
	first := Attribute{Type: 0x80, Flags: 0x8000, LastVCN: 1, DataSize: 3 * cluster,
		InitializedSize: 2*cluster + 5, AllocatedSize: 3 * cluster, MappingPairs: []byte{0x11, 1, 2, 0x01, 1, 0}}
	last := Attribute{Type: 0x80, Flags: 0x8000, FirstVCN: 2, LastVCN: 2, MappingPairs: []byte{0x11, 1, 5, 0}}
	record := Record{Attributes: []Attribute{last, first}}
	got, err := mft.fileData(record)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, got.Size)
	want := make([]byte, 3*cluster)
	copy(want, disk[2*cluster:3*cluster])
	copy(want[2*cluster:], "BBBBB")
	if n, err := got.Reader.ReadAt(buf, 0); n != len(want) || err != nil || !bytes.Equal(buf, want) {
		t.Fatalf("file data length %d, error %v, equal %t", n, err, bytes.Equal(buf, want))
	}
	for _, unsupported := range []Attribute{{Type: 0xc0}, {Type: 0x80, Flags: 1}, {Type: 0x80, Name: "alternate"}} {
		if _, err := mft.fileData(Record{Attributes: []Attribute{first, last, unsupported}}); err == nil {
			t.Fatalf("accepted unsupported attribute %+v", unsupported)
		}
	}
}
