package ntfs

import (
	"encoding/binary"
	"fmt"
	"math"
	"slices"
)

const (
	attributeListType    = 0x20
	recordNumberMask     = (1 << 48) - 1
	maxAttributeListSize = 256 << 10
	maxAttributeEntries  = 4096
	maxExtensionRecords  = 64
)

type listEntry struct {
	kind     uint32
	name     string
	firstVCN uint64
	ref      uint64
	id       uint16
}

func parseAttributeList(data []byte) ([]listEntry, error) {
	const headerSize = 26
	var entries []listEntry
	if len(data) == 0 || len(data) > maxAttributeListSize {
		return nil, fmt.Errorf("invalid or unsupported attribute list size %d", len(data))
	}
	le := binary.LittleEndian
	for len(data) != 0 {
		if len(data) < headerSize || len(entries) == maxAttributeEntries {
			return nil, fmt.Errorf("truncated or excessive attribute list entries")
		}
		size := int(le.Uint16(data[4:6]))
		if size < headerSize || size%8 != 0 || size > len(data) {
			return nil, fmt.Errorf("invalid attribute list entry length %d", size)
		}
		kind, first := le.Uint32(data[:4]), le.Uint64(data[8:16])
		if kind == 0 || kind == attributeListType || kind == 0xffffffff || first > math.MaxInt64 {
			return nil, fmt.Errorf("invalid or recursive attribute list entry")
		}
		var name string
		if n := int(data[6]) * 2; n != 0 {
			off := int(data[7])
			if off < headerSize || off%2 != 0 || off+n > size {
				return nil, fmt.Errorf("attribute list name exceeds entry bounds")
			}
			var err error
			name, err = decodeRecordName(data[off : off+n])
			if err != nil {
				return nil, fmt.Errorf("attribute list name: %w", err)
			}
		}
		entries = append(entries, listEntry{kind, name, first, le.Uint64(data[16:24]), le.Uint16(data[24:26])})
		data = data[size:]
	}
	return entries, nil
}

// ReadResolvedRecord reads one MFT record and, for an active base record,
// resolves its attribute list. Each nonresident extent remains a separate
// Attribute; only its first extent contains logical and allocation sizes.
func (m *MFT) ReadResolvedRecord(id uint64) (Record, error) {
	record, err := m.ReadRecord(id)
	if err != nil || record.Flags&1 == 0 || record.Base != 0 {
		return record, err
	}
	return m.resolveAttributes(id, record, m.ReadRecord)
}

func (m *MFT) resolveAttributes(id uint64, record Record, read func(uint64) (Record, error)) (Record, error) {
	var list *Attribute
	for i := range record.Attributes {
		if a := &record.Attributes[i]; a.Type == attributeListType {
			if list != nil || a.Name != "" || a.Flags != 0 {
				return Record{}, fmt.Errorf("invalid or unsupported attribute list layout")
			}
			list = a
		}
	}
	if list == nil {
		return record, nil
	}
	if id > recordNumberMask || record.Sequence == 0 {
		return Record{}, fmt.Errorf("invalid base reference for attribute list")
	}
	data, err := m.readAttributeList(*list)
	if err != nil {
		return Record{}, err
	}
	entries, err := parseAttributeList(data)
	if err != nil {
		return Record{}, err
	}
	base := id | uint64(record.Sequence)<<48
	referenced := map[uint64]Record{id: record}
	matched := make(map[uint64]map[int]bool)
	var attrs []Attribute
	for _, e := range entries {
		n := e.ref & recordNumberMask
		target, ok := referenced[n]
		if !ok {
			if len(referenced)-1 == maxExtensionRecords {
				return Record{}, fmt.Errorf("attribute list exceeds %d extension records", maxExtensionRecords)
			}
			if n >= m.count {
				return Record{}, fmt.Errorf("extension record %d is outside initialized MFT data", n)
			}
			target, err = read(n)
			if err != nil {
				return Record{}, fmt.Errorf("read extension record %d: %w", n, err)
			}
			if target.Base != base || target.Flags&1 == 0 {
				return Record{}, fmt.Errorf("record %d is not an active extension of record %d", n, id)
			}
			referenced[n] = target
		}
		if target.Sequence == 0 || target.Sequence != uint16(e.ref>>48) {
			return Record{}, fmt.Errorf("stale attribute list reference to record %d", n)
		}
		index, err := matchAttribute(target, e)
		if err != nil {
			return Record{}, fmt.Errorf("record %d: %w", n, err)
		}
		if matched[n] == nil {
			matched[n] = make(map[int]bool)
		}
		if matched[n][index] {
			return Record{}, fmt.Errorf("duplicate attribute list reference to record %d", n)
		}
		matched[n][index] = true
		attrs = append(attrs, target.Attributes[index])
	}
	for n, target := range referenced {
		for i, a := range target.Attributes {
			if matched[n][i] {
				continue
			}
			if n != id {
				return Record{}, fmt.Errorf("unlisted or recursive attribute %#x in extension record %d", a.Type, n)
			}
			// Some writers omit base-record attributes that never leave it,
			// including STANDARD_INFORMATION.
			if a.Type != attributeListType {
				attrs = append(attrs, a)
			}
		}
	}
	if err := m.validateResolvedExtents(attrs); err != nil {
		return Record{}, err
	}
	record.Attributes = attrs
	return record, nil
}

func matchAttribute(record Record, e listEntry) (int, error) {
	index := -1
	for i, a := range record.Attributes {
		// Some layouts use a zero ID for continuation entries.
		if a.Type != e.kind || a.Name != e.name || a.FirstVCN != e.firstVCN ||
			(a.ID != e.id && (e.id != 0 || e.firstVCN == 0)) {
			continue
		}
		if index >= 0 {
			return -1, fmt.Errorf("ambiguous attribute %#x at VCN %d", e.kind, e.firstVCN)
		}
		index = i
	}
	if index < 0 {
		return -1, fmt.Errorf("missing listed attribute %#x at VCN %d", e.kind, e.firstVCN)
	}
	return index, nil
}

func (m *MFT) readAttributeList(a Attribute) ([]byte, error) {
	if a.Resident {
		return a.Value, nil
	}
	if a.FirstVCN != 0 || a.DataSize == 0 || a.DataSize > maxAttributeListSize ||
		a.InitializedSize != a.DataSize || a.LastVCN == math.MaxUint64 ||
		a.AllocatedSize%uint64(m.clusterSize) != 0 || a.AllocatedSize/uint64(m.clusterSize) != a.LastVCN+1 {
		return nil, fmt.Errorf("invalid or unsupported nonresident attribute list")
	}
	runs, err := DecodeRuns(a.MappingPairs, 0, a.LastVCN, m.volumeClusters)
	if err != nil {
		return nil, fmt.Errorf("attribute list data runs: %w", err)
	}
	for _, run := range runs {
		if run.Sparse {
			return nil, fmt.Errorf("sparse attribute lists are unsupported")
		}
	}
	stream, err := NewStream(m.volume, runs, m.clusterSize, a.DataSize, a.InitializedSize)
	if err != nil {
		return nil, err
	}
	data := make([]byte, a.DataSize)
	if err := readExact(stream, data, 0); err != nil {
		return nil, fmt.Errorf("read attribute list value: %w", err)
	}
	return data, nil
}

type streamKey struct {
	kind uint32
	name string
}

func (m *MFT) validateResolvedExtents(attrs []Attribute) error {
	streams := make(map[streamKey][]Attribute)
	for _, a := range attrs {
		if !a.Resident {
			key := streamKey{a.Type, a.Name}
			streams[key] = append(streams[key], a)
		}
	}
	for key, extents := range streams {
		slices.SortFunc(extents, func(a, b Attribute) int {
			switch {
			case a.FirstVCN < b.FirstVCN:
				return -1
			case a.FirstVCN > b.FirstVCN:
				return 1
			default:
				return 0
			}
		})
		first := extents[0]
		if len(extents) == 1 && first.FirstVCN == 0 && first.LastVCN == math.MaxUint64 && first.DataSize == 0 {
			continue
		}
		var next uint64
		for _, a := range extents {
			if a.FirstVCN != next || a.LastVCN == math.MaxUint64 || a.Flags != first.Flags {
				return fmt.Errorf("discontinuous, overlapping or inconsistent attribute %#x %q extents at VCN %d", key.kind, key.name, a.FirstVCN)
			}
			if _, err := DecodeRuns(a.MappingPairs, a.FirstVCN, a.LastVCN, m.volumeClusters); err != nil {
				return fmt.Errorf("attribute %#x %q at VCN %d: %w", key.kind, key.name, a.FirstVCN, err)
			}
			next = a.LastVCN + 1
		}
		cluster := uint64(m.clusterSize)
		if next > math.MaxInt64/cluster || first.DataSize > next*cluster {
			return fmt.Errorf("attribute %#x %q extents do not cover its logical size", key.kind, key.name)
		}
	}
	return nil
}
