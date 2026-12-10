package ntfs

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"slices"
)

// FileData describes the unnamed data of a validated regular file.
type FileData struct {
	Reader io.ReaderAt
	Size   int64
	Names  []string
}

func (m *MFT) CheckDirectory(id uint64, sequence uint16) error {
	record, err := m.ReadResolvedRecord(id)
	if err != nil {
		return err
	}
	if sequence == 0 || record.Sequence != sequence || record.Flags&3 != 3 || record.Base != 0 {
		return errors.New("record is stale or is not an active base directory")
	}
	for _, a := range record.Attributes {
		if a.Type == 0xc0 {
			return errors.New("directory reparse points are unsupported")
		}
		if a.Type == 0x10 {
			info, err := DecodeStandardInformation(a.Value)
			if err != nil {
				return err
			}
			if info.FileAttributes&0x400 != 0 {
				return errors.New("directory reparse points are unsupported")
			}
		}
	}
	return nil
}

func (m *MFT) OpenFile(id uint64, sequence uint16) (FileData, error) {
	if id < 16 {
		return FileData{}, errors.New("recovery of reserved NTFS records is unsupported")
	}
	record, err := m.ReadResolvedRecord(id)
	if err != nil {
		return FileData{}, err
	}
	if sequence == 0 || record.Sequence != sequence || record.Flags&1 == 0 || record.Flags&2 != 0 || record.Base != 0 {
		return FileData{}, errors.New("record is stale or is not an active base file")
	}
	return m.fileData(record)
}

func (m *MFT) fileData(record Record) (FileData, error) {
	var attrs []Attribute
	var names []string
	for _, a := range record.Attributes {
		switch a.Type {
		case 0x10:
			if !a.Resident {
				return FileData{}, errors.New("nonresident STANDARD_INFORMATION is unsupported")
			}
			info, err := DecodeStandardInformation(a.Value)
			if err != nil {
				return FileData{}, err
			}
			if info.FileAttributes&(0x400|0x800|0x4000) != 0 {
				return FileData{}, errors.New("reparse, compressed, or encrypted files are unsupported")
			}
		case 0x20, 0xc0, 0x100:
			return FileData{}, fmt.Errorf("unsupported recovery attribute %#x", a.Type)
		case 0x30:
			if !a.Resident {
				return FileData{}, errors.New("nonresident FILE_NAME is unsupported")
			}
			name, err := DecodeFileName(a.Value)
			if err != nil {
				return FileData{}, err
			}
			names = append(names, name.Name)
		case 0x80:
			if a.Name != "" || a.Flags&^0x8000 != 0 || a.Resident && a.Flags != 0 {
				return FileData{}, errors.New("alternate, compressed, encrypted, or unsupported data stream")
			}
			attrs = append(attrs, a)
		}
	}
	if len(attrs) == 0 {
		return FileData{}, errors.New("record has no unnamed data stream")
	}
	slices.SortFunc(attrs, func(a, b Attribute) int { return cmp.Compare(a.FirstVCN, b.FirstVCN) })
	first := attrs[0]
	if first.FirstVCN != 0 {
		return FileData{}, errors.New("unnamed data stream has no base extent")
	}
	if first.Resident {
		if len(attrs) != 1 {
			return FileData{}, errors.New("resident data has unexpected additional extents")
		}
		return FileData{bytes.NewReader(first.Value), int64(len(first.Value)), names}, nil
	}
	if len(attrs) == 1 && first.LastVCN == ^uint64(0) && first.AllocatedSize == 0 && first.DataSize == 0 &&
		len(first.MappingPairs) != 0 && first.MappingPairs[0] == 0 {
		return FileData{bytes.NewReader(nil), 0, names}, nil
	}
	var runs []Run
	var next uint64
	for _, a := range attrs {
		if a.Resident || a.FirstVCN != next || a.Flags != first.Flags {
			return FileData{}, errors.New("invalid unnamed data extent continuity")
		}
		extent, err := DecodeRuns(a.MappingPairs, a.FirstVCN, a.LastVCN, m.volumeClusters)
		if err != nil {
			return FileData{}, err
		}
		if len(extent) > maxRuns-len(runs) {
			return FileData{}, errors.New("unnamed data has too many runs")
		}
		if first.Flags&0x8000 == 0 && slices.ContainsFunc(extent, func(r Run) bool { return r.Sparse }) {
			return FileData{}, errors.New("sparse runs on a stream without the sparse flag")
		}
		runs = append(runs, extent...)
		next = a.LastVCN + 1
	}
	if first.Flags == 0 && (first.AllocatedSize%uint64(m.clusterSize) != 0 || first.AllocatedSize/uint64(m.clusterSize) != next) {
		return FileData{}, errors.New("unnamed data run map disagrees with allocated size")
	}
	stream, err := NewStream(m.volume, runs, m.clusterSize, first.DataSize, first.InitializedSize)
	if err != nil {
		return FileData{}, err
	}
	return FileData{stream, stream.Size(), names}, nil
}
