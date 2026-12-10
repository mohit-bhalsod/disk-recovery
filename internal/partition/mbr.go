package partition

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
)

const maxEBRs = 256

type mbrEntry struct {
	kind         byte
	first, count uint64
}

func mbrEntries(boot []byte) ([4]mbrEntry, error) {
	var entries [4]mbrEntry
	if !signature(boot) {
		return entries, fmt.Errorf("missing MBR or EBR signature")
	}
	for i := range entries {
		raw := boot[446+i*16 : 462+i*16]
		e := mbrEntry{raw[4], uint64(binary.LittleEndian.Uint32(raw[8:12])), uint64(binary.LittleEndian.Uint32(raw[12:16]))}
		if (raw[0] != 0 && raw[0] != 0x80) || (e.kind == 0 && (e.first != 0 || e.count != 0)) ||
			(e.kind != 0 && (e.first == 0 || e.count == 0)) {
			return entries, fmt.Errorf("invalid MBR entry %d", i+1)
		}
		entries[i] = e
	}
	return entries, nil
}

func (e mbrEntry) extended() bool { return e.kind == 0x05 || e.kind == 0x0f || e.kind == 0x85 }

func (d decoder) mbr(ctx context.Context, boot []byte) (Table, error) {
	entries, err := mbrEntries(boot)
	if err != nil {
		return Table{}, err
	}
	for _, e := range entries {
		if e.kind == 0xee {
			if e.first != 1 || e.count != min(d.blocks-1, math.MaxUint32) {
				return Table{}, fmt.Errorf("invalid protective MBR extent")
			}
			nonempty := 0
			for _, other := range entries {
				if other.kind != 0 {
					nonempty++
				}
			}
			if nonempty != 1 {
				return Table{}, fmt.Errorf("hybrid or duplicate protective MBR entries are unsupported")
			}
			return d.gpt(ctx)
		}
	}
	table := Table{Scheme: "mbr", SectorSize: d.sector, Partitions: []Partition{}}
	var primary []Partition
	var extended mbrEntry
	for i, e := range entries {
		if e.kind == 0 {
			continue
		}
		if e.first >= d.blocks || e.count > d.blocks-e.first {
			return Table{}, fmt.Errorf("MBR entry %d exceeds disk bounds", i+1)
		}
		p := d.entry(i+1, e.first, e.count, fmt.Sprintf("0x%02x", e.kind))
		primary = append(primary, p)
		if e.extended() {
			if extended.kind != 0 {
				return Table{}, fmt.Errorf("multiple extended MBR partitions")
			}
			extended = e
		} else {
			table.Partitions = append(table.Partitions, p)
		}
	}
	if err := validateOverlaps(primary); err != nil {
		return Table{}, err
	}
	if extended.kind != 0 {
		logical, err := d.ebr(ctx, extended)
		if err != nil {
			return Table{}, err
		}
		table.Partitions = append(table.Partitions, logical...)
	}
	return table, nil
}

func (d decoder) ebr(ctx context.Context, container mbrEntry) ([]Partition, error) {
	base, limit := container.first, container.first+container.count
	var parts, occupied []Partition
	seen := make(map[uint64]bool)
	var boot [512]byte
	for lba := base; ; {
		if seen[lba] {
			return nil, fmt.Errorf("cyclic EBR chain at LBA %d", lba)
		}
		if len(seen) == maxEBRs {
			return nil, fmt.Errorf("EBR chain exceeds %d records", maxEBRs)
		}
		seen[lba] = true
		if err := d.read(ctx, boot[:], int64(lba)*d.sector); err != nil {
			return nil, err
		}
		entries, err := mbrEntries(boot[:])
		if err != nil {
			return nil, fmt.Errorf("EBR at LBA %d: %w", lba, err)
		}
		data, link := entries[0], entries[1]
		if data.kind == 0 || data.kind == 0xee || data.extended() || entries[2].kind != 0 || entries[3].kind != 0 {
			return nil, fmt.Errorf("invalid logical partition entries at EBR LBA %d", lba)
		}
		if data.first >= limit-lba || data.count > limit-lba-data.first {
			return nil, fmt.Errorf("logical partition at EBR LBA %d exceeds its extended partition", lba)
		}
		p := d.entry(5+len(parts), lba+data.first, data.count, fmt.Sprintf("0x%02x", data.kind))
		parts = append(parts, p)
		occupied = append(occupied, p, d.entry(-p.Number, lba, 1, "EBR"))
		if link.kind == 0 {
			return parts, validateOverlaps(occupied)
		}
		if !link.extended() || link.first >= container.count || link.count > container.count-link.first {
			return nil, fmt.Errorf("invalid next EBR link at LBA %d", lba)
		}
		lba = base + link.first
	}
}
