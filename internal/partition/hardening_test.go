package partition

import (
	"bytes"
	"testing"
)

func FuzzPartitionTable(f *testing.F) {
	f.Add(gptFixture(512), false)
	f.Add(gptFixture(4096), true)
	mbr := make([]byte, 64*512)
	mbrRecord(mbr, 0, 0x0f, 2, 50)
	mbrRecord(mbr[2*512:], 0, 7, 1, 4)
	f.Add(mbr, false)
	f.Add(mbr[:511], false)
	f.Fuzz(func(t *testing.T, data []byte, largeSector bool) {
		if len(data) > 1<<20 {
			t.Skip()
		}
		sector := int64(512)
		if largeSector {
			sector = 4096
		}
		table, err := Read(t.Context(), fixture{bytes.NewReader(data), sector}, nil)
		if err != nil {
			return
		}
		size := int64(len(data))
		for _, p := range table.Partitions {
			if p.Offset < 0 || p.Size <= 0 || p.Offset > size || p.Size > size-p.Offset ||
				p.Offset%table.SectorSize != 0 || p.Size%table.SectorSize != 0 {
				t.Fatalf("partition exceeds source geometry: %+v", p)
			}
		}
		if err := validateOverlaps(table.Partitions); err != nil {
			t.Fatal(err)
		}
	})
}
