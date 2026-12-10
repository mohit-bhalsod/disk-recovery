package ntfs

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
)

// AllocationPrefix returns the MFT allocation bits needed to scan limit
// records. A nil bitmap means no bitmap attribute was available.
func (m *MFT) AllocationPrefix(limit uint64) ([]byte, error) {
	record, err := m.ReadResolvedRecord(0)
	if err != nil {
		return nil, err
	}
	var attrs []Attribute
	for _, a := range record.Attributes {
		if a.Type == 0xb0 && a.Name == "" {
			attrs = append(attrs, a)
		}
	}
	if len(attrs) == 0 {
		return nil, nil
	}
	return m.bitmapPrefix(attrs, min(limit, m.count))
}

func (m *MFT) bitmapPrefix(attrs []Attribute, limit uint64) ([]byte, error) {
	if limit > 8<<20 {
		return nil, errors.New("allocation bitmap read exceeds scan limit")
	}
	size := (limit + 7) / 8
	slices.SortFunc(attrs, func(a, b Attribute) int { return cmp.Compare(a.FirstVCN, b.FirstVCN) })
	first := attrs[0]
	if first.Resident {
		if len(attrs) != 1 || first.Flags != 0 || size > uint64(len(first.Value)) {
			return nil, errors.New("invalid resident MFT bitmap")
		}
		return validateMFTBits(slices.Clone(first.Value[:size]))
	}
	var next uint64
	var runs []Run
	for _, attr := range attrs {
		if attr.Flags != 0 || attr.Resident || attr.FirstVCN != next {
			return nil, errors.New("invalid MFT bitmap extents")
		}
		extent, err := DecodeRuns(attr.MappingPairs, next, attr.LastVCN, m.volumeClusters)
		if err != nil || len(extent) > maxRuns-len(runs) || slices.ContainsFunc(extent, func(run Run) bool { return run.Sparse }) {
			return nil, errors.New("invalid MFT bitmap mapping pairs")
		}
		runs = append(runs, extent...)
		next = attr.LastVCN + 1
	}
	if size > first.InitializedSize {
		return nil, errors.New("MFT allocation bitmap does not cover the scan")
	}
	stream, err := NewStream(m.volume, runs, m.clusterSize, first.DataSize, first.InitializedSize)
	if err != nil {
		return nil, err
	}
	bits := make([]byte, size)
	if err := readExact(stream, bits, 0); err != nil {
		return nil, fmt.Errorf("read MFT allocation bitmap: %w", err)
	}
	return validateMFTBits(bits)
}

func validateMFTBits(bits []byte) ([]byte, error) {
	if len(bits) != 0 && bits[0]&0x21 != 0x21 {
		return nil, errors.New("MFT allocation bitmap marks record 0 or the root directory free")
	}
	return bits, nil
}

// RecordAllocated reports whether a record is marked in an allocation prefix.
// An absent or shorter prefix leaves the record eligible for inspection.
func RecordAllocated(bits []byte, id uint64) bool {
	return id/8 >= uint64(len(bits)) || bits[id/8]&(1<<(id%8)) != 0
}
