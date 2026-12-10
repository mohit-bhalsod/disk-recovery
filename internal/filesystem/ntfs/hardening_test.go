package ntfs

import (
	"encoding/binary"
	"testing"

	"disk-recovery/internal/storage"
)

func FuzzBootGeometry(f *testing.F) {
	const size = 128 * 512
	valid := make([]byte, 512)
	copy(valid[3:], "NTFS    ")
	le := binary.LittleEndian
	le.PutUint16(valid[11:], 512)
	valid[13], valid[64] = 1, 246
	le.PutUint64(valid[40:], 128)
	le.PutUint64(valid[48:], 4)
	le.PutUint64(valid[56:], 80)
	valid[510], valid[511] = 0x55, 0xaa
	f.Add(valid, int64(size))
	f.Add(valid[:511], int64(size))
	f.Add(valid, int64(size-1))
	f.Add(valid, int64(-1))
	f.Fuzz(func(t *testing.T, sector []byte, size int64) {
		g, err := parseBoot(sector, size)
		if err != nil {
			return
		}
		if !storage.ValidSectorSize(g.SectorSize) || g.TotalSectors <= 0 ||
			g.TotalSectors > size/g.SectorSize || g.ClusterSize < g.SectorSize ||
			g.ClusterSize > 2<<20 || g.RecordSize < 512 || g.RecordSize > 64<<10 {
			t.Fatalf("accepted out-of-range boot geometry: %+v for %d bytes", g, size)
		}
		limit := uint64((g.TotalSectors*g.SectorSize - g.RecordSize) / g.ClusterSize)
		if g.MFTCluster == 0 || g.MirrorCluster == 0 || max(g.MFTCluster, g.MirrorCluster) > limit {
			t.Fatalf("accepted out-of-range MFT location: %+v", g)
		}
	})
}

func FuzzMappingPairs(f *testing.F) {
	f.Add([]byte{0x11, 2, 10, 0x01, 1, 0x11, 3, 0xfc, 0}, uint64(8), uint64(13), uint64(16))
	f.Add([]byte{0x81, 2, 0, 0, 0, 0, 0, 0, 0, 0x80, 0}, uint64(0), uint64(1), uint64(16))
	f.Add([]byte{0x11, 1}, uint64(0), uint64(0), uint64(16))
	f.Fuzz(func(t *testing.T, pairs []byte, first, last, volume uint64) {
		if len(pairs) > 64<<10 {
			t.Skip()
		}
		runs, err := DecodeRuns(pairs, first, last, volume)
		if err != nil {
			return
		}
		next := first
		for _, run := range runs {
			if run.VCN != next || run.Length == 0 || run.Length > last+1-next ||
				!run.Sparse && (run.LCN >= volume || run.Length > volume-run.LCN) {
				t.Fatalf("invalid run %+v in accepted map", run)
			}
			next += run.Length
		}
		if next != last+1 {
			t.Fatalf("accepted discontinuous mapping ending at VCN %d", next)
		}
	})
}

type virtualVolume int64

func (v virtualVolume) Size() int64     { return int64(v) }
func (virtualVolume) SectorSize() int64 { return 512 }
func (virtualVolume) Close() error      { return nil }
func (v virtualVolume) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 || off > int64(v) || int64(len(p)) > int64(v)-off {
		panic("benchmark read escaped synthetic volume")
	}
	clear(p)
	return len(p), nil
}

func BenchmarkFragmentedStream64MiB(b *testing.B) {
	const cluster, clustersPerRun, count = 4096, 4, 4096
	const length = cluster * clustersPerRun * count
	src := virtualVolume(2 * length)
	view, err := storage.NewView(src, 0, src.Size())
	if err != nil {
		b.Fatal(err)
	}
	runs := make([]Run, count)
	for i := range runs {
		runs[i] = Run{VCN: uint64(i * clustersPerRun), Length: clustersPerRun, LCN: uint64(i * 2 * clustersPerRun)}
	}
	stream, err := NewStream(view, runs, cluster, length, length)
	if err != nil {
		b.Fatal(err)
	}
	buf := make([]byte, 1<<20)
	b.SetBytes(length)
	b.ReportAllocs()
	for b.Loop() {
		for off := int64(0); off < stream.Size(); off += int64(len(buf)) {
			if n, err := stream.ReadAt(buf, off); err != nil || n != len(buf) {
				b.Fatalf("read at %d = %d, %v", off, n, err)
			}
		}
	}
}
