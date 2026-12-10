package partition

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"strings"
	"testing"
)

type fixture struct {
	*bytes.Reader
	sector int64
}

func (f fixture) SectorSize() int64 { return f.sector }
func (f fixture) Close() error      { return nil }

func parse(t *testing.T, data []byte, sector int64, offset *int64) (Table, error) {
	t.Helper()
	return Read(t.Context(), fixture{bytes.NewReader(data), sector}, offset)
}

func markBoot(boot []byte) {
	boot[510], boot[511] = 0x55, 0xaa
}

func mbrRecord(boot []byte, i int, kind byte, first, length uint32) {
	markBoot(boot)
	raw := boot[446+16*i:]
	raw[4] = kind
	binary.LittleEndian.PutUint32(raw[8:], first)
	binary.LittleEndian.PutUint32(raw[12:], length)
}

func TestMBRAndEBR(t *testing.T) {
	const sector = 512
	build := func() []byte {
		data := make([]byte, 96*sector)
		mbrRecord(data, 1, 7, 2, 10)
		mbrRecord(data, 3, 0x0f, 20, 70)
		mbrRecord(data[20*sector:], 0, 7, 1, 5)
		mbrRecord(data[20*sector:], 1, 0x0f, 20, 40)
		mbrRecord(data[40*sector:], 0, 0x83, 2, 7)
		return data
	}
	table, err := parse(t, build(), sector, nil)
	want := []Partition{
		{Number: 2, Offset: 2 * sector, Size: 10 * sector, Type: "0x07"},
		{Number: 5, Offset: 21 * sector, Size: 5 * sector, Type: "0x07"},
		{Number: 6, Offset: 42 * sector, Size: 7 * sector, Type: "0x83"},
	}
	if err != nil || table.Scheme != "mbr" || len(table.Partitions) != len(want) {
		t.Fatalf("Read = %+v, %v", table, err)
	}
	for i, part := range table.Partitions {
		if part != want[i] {
			t.Errorf("partition %d = %+v, want %+v", i, part, want[i])
		}
	}
	for _, tc := range []struct {
		name   string
		mutate func([]byte) []byte
		want   string
	}{
		{"missing signature", func(b []byte) []byte { b[511] = 0; return b }, "signature"},
		{"truncated", func(b []byte) []byte { return b[:len(b)-1] }, "not a multiple"},
		{"aligned truncation", func(b []byte) []byte { return b[:80*sector] }, "exceeds disk"},
		{"overlapping primary", func(b []byte) []byte { mbrRecord(b, 0, 7, 8, 4); return b }, "overlaps"},
		{"cycle", func(b []byte) []byte { mbrRecord(b[40*sector:], 1, 0x0f, 20, 30); return b }, "cyclic"},
		{"logical and EBR overlap", func(b []byte) []byte { mbrRecord(b[20*sector:], 0, 7, 1, 20); return b }, "overlaps"},
		{"invalid link", func(b []byte) []byte { mbrRecord(b[20*sector:], 1, 7, 20, 30); return b }, "invalid next EBR"},
		{"invalid entry", func(b []byte) []byte { mbrRecord(b, 0, 7, 0, 3); return b }, "invalid MBR entry"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := parse(t, tc.mutate(build()), sector, nil); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Read error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestEBRLimit(t *testing.T) {
	const sector = 512
	data := make([]byte, (2*maxEBRs+5)*sector)
	mbrRecord(data, 0, 0x0f, 1, 2*maxEBRs+2)
	for i := range maxEBRs + 1 {
		boot := data[(1+i*2)*sector:]
		mbrRecord(boot, 0, 7, 1, 1)
		if i < maxEBRs {
			mbrRecord(boot, 1, 0x0f, uint32((i+1)*2), 2)
		}
	}
	if _, err := parse(t, data, sector, nil); err == nil || !strings.Contains(err.Error(), "chain exceeds") {
		t.Fatalf("Read error = %v", err)
	}
}

func gptFixture(sector int) []byte {
	const blocks = 128
	arrayBlocks := 16384 / sector
	data := make([]byte, blocks*sector)
	mbrRecord(data, 0, 0xee, 1, blocks-1)
	array := make([]byte, 16384)
	le := binary.LittleEndian
	entry := array[128:256]
	le.PutUint32(entry[0:], 0x12345678)
	le.PutUint16(entry[4:], 0xabcd)
	entry[16] = 2
	le.PutUint64(entry[32:], 40)
	le.PutUint64(entry[40:], 49)
	le.PutUint16(entry[56:], 'A')
	le.PutUint16(entry[58:], 0xd83d)
	le.PutUint16(entry[60:], 0xde00)
	for _, side := range [][3]int{{1, blocks - 1, 2}, {blocks - 1, 1, blocks - 1 - arrayBlocks}} {
		headerAt, alternate, entriesAt := side[0], side[1], side[2]
		header := data[headerAt*sector : (headerAt+1)*sector]
		copy(header, "EFI PART")
		le.PutUint32(header[8:], 0x10000)
		le.PutUint32(header[12:], 92)
		le.PutUint64(header[24:], uint64(headerAt))
		le.PutUint64(header[32:], uint64(alternate))
		le.PutUint64(header[40:], uint64(2+arrayBlocks))
		le.PutUint64(header[48:], uint64(blocks-2-arrayBlocks))
		header[56] = 1
		le.PutUint64(header[72:], uint64(entriesAt))
		le.PutUint32(header[80:], 128)
		le.PutUint32(header[84:], 128)
		le.PutUint32(header[88:], crc32.ChecksumIEEE(array))
		copy(data[entriesAt*sector:], array)
		headerCRC(header)
	}
	return data
}

func headerCRC(header []byte) {
	clear(header[16:20])
	binary.LittleEndian.PutUint32(header[16:], crc32.ChecksumIEEE(header[:92]))
}

func modifyGPT(data []byte, lba int, modify func([]byte)) {
	const sector = 512
	header := data[lba*sector:]
	at := binary.LittleEndian.Uint64(header[72:]) * sector
	array := data[at : at+16384]
	modify(array)
	binary.LittleEndian.PutUint32(header[88:], crc32.ChecksumIEEE(array))
	headerCRC(header)
}

func TestGPTBothSectorSizes(t *testing.T) {
	for _, sector := range []int{512, 4096} {
		table, err := parse(t, gptFixture(sector), int64(sector), nil)
		if err != nil || table.Scheme != "gpt" || len(table.Diagnostics) != 0 || len(table.Partitions) != 1 {
			t.Fatalf("sector %d: %+v, %v", sector, table, err)
		}
		want := Partition{Number: 2, Offset: int64(40 * sector), Size: int64(10 * sector),
			Type: "12345678-abcd-0000-0000-000000000000", Name: "A😀"}
		if table.Partitions[0] != want {
			t.Errorf("got %+v, want %+v", table.Partitions[0], want)
		}
	}
}

func TestGPTCorruption(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func([]byte)
		want   string
		fatal  bool
	}{
		{"primary header CRC fallback", func(b []byte) { b[512+56]++ }, "using backup GPT", false},
		{"backup array CRC", func(b []byte) { b[(127-32)*512]++ }, "entry array CRC", false},
		{"both bad", func(b []byte) { b[512+16]++; b[127*512+16]++ }, "header CRC", true},
		{"hybrid", func(b []byte) { mbrRecord(b, 2, 7, 40, 10) }, "hybrid", true},
		{"both valid but different", func(b []byte) { modifyGPT(b, 127, func(a []byte) { a[128+56] = 'B' }) }, "disagree", true},
		{"array dimensions overflow", func(b []byte) {
			for _, lba := range []int{1, 127} {
				header := b[lba*512:]
				binary.LittleEndian.PutUint32(header[84:], 1<<31)
				headerCRC(header)
			}
		}, "dimensions", true},
		{"bad entry names", func(b []byte) {
			for _, lba := range []int{1, 127} {
				modifyGPT(b, lba, func(a []byte) { binary.LittleEndian.PutUint16(a[128+60:], 0) })
			}
		}, "UTF-16", true},
		{"overlap", func(b []byte) {
			for _, lba := range []int{1, 127} {
				modifyGPT(b, lba, func(a []byte) {
					copy(a[:128], a[128:256])
					a[16] = 7
				})
			}
		}, "overlaps", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := gptFixture(512)
			tc.mutate(data)
			result, err := parse(t, data, 512, nil)
			if tc.fatal {
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("Read error = %v, want %q", err, tc.want)
				}
			} else if err != nil || len(result.Diagnostics) != 1 || !strings.Contains(result.Diagnostics[0], tc.want) || len(result.Partitions) != 1 {
				t.Fatalf("Read = %+v, %v; want diagnostic %q and one partition", result, err, tc.want)
			}
		})
	}
}

func TestNTFSOffsetBoundsAndCancellation(t *testing.T) {
	data := make([]byte, 4096)
	start := int64(1024)
	boot := data[start:]
	markBoot(boot)
	copy(boot[3:], "NTFS    ")
	binary.LittleEndian.PutUint16(boot[11:], 512)
	binary.LittleEndian.PutUint64(boot[40:], 6)
	table, err := parse(t, data, 512, &start)
	if err != nil || table.Scheme != "ntfs" || len(table.Partitions) != 1 || table.Partitions[0].Offset != start {
		t.Fatalf("Read at offset = %+v, %v", table, err)
	}
	if table, err := parse(t, boot, 512, nil); err != nil || table.Scheme != "ntfs" || table.Partitions[0].Size != 3072 {
		t.Fatalf("standalone Read = %+v, %v", table, err)
	}
	if _, err := parse(t, data[:len(data)-1], 512, &start); err == nil {
		t.Fatal("accepted truncated NTFS")
	}
	for _, invalid := range []int64{-512, 1025, 1 << 62} {
		if _, err := parse(t, data, 512, &invalid); err == nil {
			t.Fatalf("accepted offset %d", invalid)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Read(ctx, fixture{bytes.NewReader(data), 512}, &start); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Read = %v", err)
	}
}
