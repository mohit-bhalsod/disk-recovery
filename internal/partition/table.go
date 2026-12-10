// Package partition reads partition metadata without modifying the source.
package partition

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"slices"

	"disk-recovery/internal/storage"
)

type Partition struct {
	Number int    `json:"number"`
	Offset int64  `json:"offset_bytes"`
	Size   int64  `json:"size_bytes"`
	Type   string `json:"type"`
	Name   string `json:"name,omitempty"`
}

type Table struct {
	Scheme      string      `json:"scheme"`
	SectorSize  int64       `json:"logical_sector_bytes"`
	Partitions  []Partition `json:"partitions"`
	Diagnostics []string    `json:"diagnostics,omitempty"`
}

type decoder struct {
	src    storage.Reader
	sector int64
	blocks uint64
}

// Read detects NTFS volume images or reads the partition table at LBA 0.
// An explicit offset selects a standalone NTFS boot sector within the source.
func Read(ctx context.Context, src storage.Reader, offset *int64) (Table, error) {
	sector := src.SectorSize()
	if !storage.ValidSectorSize(sector) || src.Size() < 512 {
		return Table{}, fmt.Errorf("invalid source geometry: %d bytes, %d bytes per sector", src.Size(), sector)
	}
	d := decoder{src: src, sector: sector, blocks: uint64(src.Size() / sector)}
	at := int64(0)
	if offset != nil {
		at = *offset
		if at < 0 || at%sector != 0 || at > src.Size()-512 {
			return Table{}, fmt.Errorf("NTFS boot offset %d is outside the source or unaligned", at)
		}
	}
	var boot [512]byte
	if err := d.read(ctx, boot[:], at); err != nil {
		return Table{}, err
	}
	if offset != nil || string(boot[3:11]) == "NTFS    " {
		return ntfsVolume(boot[:], at, src.Size())
	}
	if src.Size()%sector != 0 {
		return Table{}, fmt.Errorf("disk length %d is not a multiple of logical sector size %d", src.Size(), sector)
	}
	return d.mbr(ctx, boot[:])
}

func ntfsVolume(boot []byte, offset, size int64) (Table, error) {
	if string(boot[3:11]) != "NTFS    " || !signature(boot) {
		return Table{}, fmt.Errorf("missing NTFS boot signature at byte %d", offset)
	}
	bps := int64(binary.LittleEndian.Uint16(boot[11:13]))
	sectors := binary.LittleEndian.Uint64(boot[40:48])
	if !storage.ValidSectorSize(bps) || offset%bps != 0 || sectors == 0 || sectors > uint64((size-offset)/bps) {
		return Table{}, fmt.Errorf("invalid or truncated NTFS volume geometry at byte %d", offset)
	}
	return Table{Scheme: "ntfs", SectorSize: bps, Partitions: []Partition{
		{Number: 1, Offset: offset, Size: int64(sectors) * bps, Type: "NTFS"},
	}}, nil
}

func (d decoder) read(ctx context.Context, p []byte, offset int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if offset < 0 || offset > d.src.Size() || int64(len(p)) > d.src.Size()-offset {
		return fmt.Errorf("metadata read at byte %d for %d bytes exceeds source", offset, len(p))
	}
	n, err := d.src.ReadAt(p, offset)
	if err == nil && n != len(p) {
		err = io.ErrUnexpectedEOF
	}
	if err != nil {
		return fmt.Errorf("read metadata at byte %d: %w", offset, err)
	}
	return nil
}

func signature(boot []byte) bool { return boot[510] == 0x55 && boot[511] == 0xaa }

func (d decoder) entry(number int, first, count uint64, kind string) Partition {
	return Partition{Number: number, Offset: int64(first) * d.sector, Size: int64(count) * d.sector, Type: kind}
}

func validateOverlaps(parts []Partition) error {
	ordered := slices.Clone(parts)
	slices.SortFunc(ordered, func(a, b Partition) int {
		switch {
		case a.Offset < b.Offset:
			return -1
		case a.Offset > b.Offset:
			return 1
		default:
			return 0
		}
	})
	for i := 1; i < len(ordered); i++ {
		prev, next := ordered[i-1], ordered[i]
		if next.Offset-prev.Offset < prev.Size {
			return fmt.Errorf("partition %d overlaps partition %d at byte %d", prev.Number, next.Number, next.Offset)
		}
	}
	return nil
}
