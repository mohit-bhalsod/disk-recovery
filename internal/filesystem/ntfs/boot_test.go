package ntfs

import (
	"bytes"
	"encoding/binary"
	"errors"
	"testing"

	"disk-recovery/internal/storage"
)

func TestBootGeometry(t *testing.T) {
	const size = 1 << 20
	for _, tc := range []struct {
		name string
		pos  int
		b    byte
		want int64
	}{
		{"negative record exponent", 64, 246, 1024},
		{"positive cluster count", 64, 2, 8192},
		{"minimum signed byte", 64, 128, 0},
		{"invalid cluster count", 13, 3, 0},
		{"encoded cluster exponent", 13, 253, 1024},
		{"corrupt signature", 511, 0, 0},
		{"truncated volume", 41, 255, 0},
		{"mirror overlaps MFT", 56, 4, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			boot := make([]byte, 512)
			copy(boot[3:], "NTFS    ")
			le := binary.LittleEndian
			le.PutUint16(boot[11:], 512)
			boot[13], boot[64] = 8, 246
			le.PutUint64(boot[40:], size/512)
			le.PutUint64(boot[48:], 4)
			le.PutUint64(boot[56:], 100)
			boot[510], boot[511] = 0x55, 0xaa
			boot[tc.pos] = tc.b
			got, err := parseBoot(boot, size)
			if tc.want == 0 {
				if err == nil {
					t.Fatalf("accepted corrupt boot sector: %+v", got)
				}
			} else if err != nil || got.RecordSize != tc.want || got.ClusterSize != 4096 || got.MFTCluster != 4 {
				t.Fatalf("geometry = %+v, %v", got, err)
			}
		})
	}
}

type bootFixture struct {
	*bytes.Reader
	sector        int64
	brokenPrimary bool
}

func (f bootFixture) SectorSize() int64 { return f.sector }
func (f bootFixture) Close() error      { return nil }

func (f bootFixture) ReadAt(p []byte, off int64) (int, error) {
	if off == 0 && f.brokenPrimary {
		return 0, errors.New("simulated unreadable primary boot sector")
	}
	return f.Reader.ReadAt(p, off)
}

func TestBackupBoot(t *testing.T) {
	for _, tc := range []struct {
		name                                string
		sector, expected                    int64
		primaryValid, unreadable, extraByte bool
		declaredDelta                       int64
		wantOK, wantBackup                  bool
	}{
		{name: "prefer primary", sector: 512, expected: 512, primaryValid: true, wantOK: true},
		{name: "damaged primary", sector: 512, expected: 512, wantOK: true, wantBackup: true},
		{name: "unreadable primary", sector: 4096, expected: 4096, unreadable: true, wantOK: true, wantBackup: true},
		{name: "stale backup", sector: 512, expected: 512, declaredDelta: -2},
		{name: "backup would overlap data", sector: 512, expected: 512, declaredDelta: 1},
		{name: "wrong sector size", sector: 4096, expected: 512},
		{name: "unaligned extent", sector: 512, expected: 512, extraByte: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const sectors = 64
			image := make([]byte, sectors*tc.sector)
			last := image[(sectors-1)*tc.sector:]
			copy(last[3:], "NTFS    ")
			le := binary.LittleEndian
			le.PutUint16(last[11:], uint16(tc.sector))
			last[13], last[64] = 1, 246
			le.PutUint64(last[40:], uint64(sectors-1+tc.declaredDelta))
			le.PutUint64(last[48:], 4)
			le.PutUint64(last[56:], 20)
			last[510], last[511] = 0x55, 0xaa
			if tc.primaryValid {
				copy(image, last)
			}
			if tc.extraByte {
				image = append(image, 0)
			}
			f := bootFixture{Reader: bytes.NewReader(image), sector: tc.expected, brokenPrimary: tc.unreadable}
			view, err := storage.NewView(f, 0, int64(len(image)))
			if err != nil {
				t.Fatal(err)
			}
			got, err := ReadBootWithFallback(view, tc.expected)
			if tc.wantOK {
				if err != nil || got.UsedBackup != tc.wantBackup || got.SectorSize != tc.sector {
					t.Fatalf("ReadBootWithFallback = %+v, %v", got, err)
				}
			} else if err == nil {
				t.Fatalf("accepted unsafe fallback: %+v", got)
			}
		})
	}
}
