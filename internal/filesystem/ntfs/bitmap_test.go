package ntfs

import (
	"bytes"
	"testing"

	"disk-recovery/internal/storage"
)

func TestMFTBitmapPrefix(t *testing.T) {
	data := make([]byte, 3*512)
	data[512], data[513] = 0x21, 0x02
	src := syntheticRunReader{bytes.NewReader(data)}
	view, err := storage.NewView(src, 0, src.Size())
	if err != nil {
		t.Fatal(err)
	}
	mft := MFT{volume: view, volumeClusters: 3, clusterSize: 512}
	attr := Attribute{LastVCN: 0, DataSize: 2, InitializedSize: 2, AllocatedSize: 512,
		MappingPairs: []byte{0x11, 1, 1, 0}}
	bits, err := mft.bitmapPrefix([]Attribute{attr}, 10)
	if err != nil || !bytes.Equal(bits, []byte{0x21, 0x02}) || !RecordAllocated(bits, 9) ||
		RecordAllocated(bits, 8) || !RecordAllocated(nil, 0) {
		t.Fatalf("bitmap %v, error %v", bits, err)
	}
	if _, err := mft.bitmapPrefix([]Attribute{attr}, 17); err == nil {
		t.Fatal("accepted bitmap shorter than scan")
	}
	data[512] = 0
	if _, err := mft.bitmapPrefix([]Attribute{attr}, 10); err == nil {
		t.Fatal("accepted bitmap marking record 0 and root as free")
	}
}
