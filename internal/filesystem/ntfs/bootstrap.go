package ntfs

import (
	"fmt"
	"slices"
)

// Extend the trusted MFT prefix only when the next extension record is
// readable through that prefix. A circular layout cannot bootstrap itself.
func (m *MFT) extendBootstrap(base Record, data, list Attribute, runs []Run) ([]Run, uint64, error) {
	raw, err := m.readAttributeList(list)
	if err != nil {
		return nil, 0, err
	}
	entries, err := parseAttributeList(raw)
	if err != nil {
		return nil, 0, err
	}
	entries = slices.DeleteFunc(entries, func(e listEntry) bool { return e.kind != 0x80 || e.name != "" })
	slices.SortFunc(entries, func(a, b listEntry) int {
		if a.firstVCN < b.firstVCN {
			return -1
		}
		if a.firstVCN > b.firstVCN {
			return 1
		}
		return 0
	})
	baseRef := uint64(base.Sequence) << 48
	if base.Sequence == 0 || len(entries) == 0 || entries[0].ref != baseRef ||
		entries[0].firstVCN != 0 || entries[0].id != data.ID || len(entries) > maxExtensionRecords+1 {
		return nil, 0, fmt.Errorf("invalid record 0 data references")
	}
	cluster := uint64(m.clusterSize)
	next := data.LastVCN + 1
	for _, e := range entries[1:] {
		if e.firstVCN != next {
			return nil, 0, fmt.Errorf("unmapped or duplicate MFT extent at VCN %d", next)
		}
		if next > data.AllocatedSize/cluster {
			return nil, 0, fmt.Errorf("MFT mapping exceeds its allocated size")
		}
		prefix := min(next*cluster, data.InitializedSize)
		id := e.ref & recordNumberMask
		if id >= prefix/uint64(m.recordSize) {
			return nil, 0, fmt.Errorf("MFT extension %d is outside the established mapping", id)
		}
		target := base
		if id != 0 {
			stream, err := NewStream(m.volume, runs, m.clusterSize, prefix, prefix)
			if err != nil {
				return nil, 0, err
			}
			raw := make([]byte, m.recordSize)
			if err := readExact(stream, raw, int64(id)*m.recordSize); err != nil {
				return nil, 0, err
			}
			target, err = ParseRecord(raw, m.sectorSize)
			if err != nil {
				return nil, 0, err
			}
			if target.Base != baseRef || target.Flags&1 == 0 {
				return nil, 0, fmt.Errorf("record %d is not an active MFT extension", id)
			}
		}
		if target.Sequence == 0 || target.Sequence != uint16(e.ref>>48) {
			return nil, 0, fmt.Errorf("stale MFT extension %d", id)
		}
		index, err := matchAttribute(target, e)
		if err != nil {
			return nil, 0, err
		}
		a := target.Attributes[index]
		if a.Resident || a.Flags != 0 || a.LastVCN >= data.AllocatedSize/cluster {
			return nil, 0, fmt.Errorf("invalid MFT data extent in record %d", id)
		}
		extent, err := DecodeRuns(a.MappingPairs, next, a.LastVCN, m.volumeClusters)
		if err != nil {
			return nil, 0, err
		}
		if len(extent) > maxRuns-len(runs) || slices.ContainsFunc(extent, func(run Run) bool { return run.Sparse }) {
			return nil, 0, fmt.Errorf("sparse or excessive MFT runs")
		}
		runs = append(runs, extent...)
		next = a.LastVCN + 1
	}
	return runs, next, nil
}
