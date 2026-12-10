package ntfs

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"unicode/utf16"

	"disk-recovery/internal/storage"
)

type Record struct {
	Sequence   uint16
	Flags      uint16
	Base       uint64
	Attributes []Attribute
}

type Attribute struct {
	Type            uint32
	ID              uint16
	Name            string
	Flags           uint16
	Resident        bool
	Value           []byte
	MappingPairs    []byte
	FirstVCN        uint64
	LastVCN         uint64
	AllocatedSize   uint64
	DataSize        uint64
	InitializedSize uint64
}

// ParseRecord validates and restores the update-sequence trailers before
// decoding a FILE record. Returned byte fields own a copy of the record.
func ParseRecord(raw []byte, sectorSize int64) (Record, error) {
	const stride = 512 // On-disk update-sequence stride, including on 4K media.
	if !storage.ValidSectorSize(sectorSize) || len(raw) < stride || len(raw) > 64<<10 ||
		len(raw)&(len(raw)-1) != 0 || string(raw[:4]) != "FILE" {
		return Record{}, fmt.Errorf("invalid FILE record signature or geometry")
	}
	le := binary.LittleEndian
	offset := int(le.Uint16(raw[4:6]))
	count := int(le.Uint16(raw[6:8]))
	first := int(le.Uint16(raw[20:22]))
	used := int64(le.Uint32(raw[24:28]))
	allocated := int64(le.Uint32(raw[28:32]))
	if offset < 42 || offset%2 != 0 || count != len(raw)/stride+1 ||
		offset+count*2 > min(first, stride-2) {
		return Record{}, fmt.Errorf("invalid FILE update sequence array")
	}
	if first%8 != 0 || int64(first)+4 > used || used > allocated || allocated != int64(len(raw)) {
		return Record{}, fmt.Errorf("invalid FILE attribute range")
	}
	sequence := le.Uint16(raw[offset:])
	for i := 1; i < count; i++ {
		if le.Uint16(raw[i*stride-2:]) != sequence {
			return Record{}, fmt.Errorf("FILE update sequence mismatch at byte %d", i*stride-2)
		}
	}
	buf := bytes.Clone(raw)
	for i := 1; i < count; i++ {
		copy(buf[i*stride-2:i*stride], raw[offset+2*i:offset+2*i+2])
	}
	record := Record{Sequence: le.Uint16(buf[16:18]), Flags: le.Uint16(buf[22:24]), Base: le.Uint64(buf[32:40])}
	for remaining := buf[first:used]; len(remaining) >= 4; {
		kind := le.Uint32(remaining)
		if kind == 0xffffffff {
			return record, nil
		}
		if len(remaining) < 16 {
			return Record{}, fmt.Errorf("truncated FILE attribute header")
		}
		length := int64(le.Uint32(remaining[4:8]))
		if length < 16 || length%8 != 0 || length > int64(len(remaining)) {
			return Record{}, fmt.Errorf("invalid FILE attribute length %d", length)
		}
		attr, err := parseAttribute(remaining[:length], kind)
		if err != nil {
			return Record{}, fmt.Errorf("attribute %#x: %w", kind, err)
		}
		record.Attributes = append(record.Attributes, attr)
		remaining = remaining[length:]
	}
	return Record{}, fmt.Errorf("missing FILE attribute end marker")
}

func parseAttribute(data []byte, kind uint32) (Attribute, error) {
	le := binary.LittleEndian
	a := Attribute{Type: kind, ID: le.Uint16(data[14:16]), Flags: le.Uint16(data[12:14]), Resident: data[8] == 0}
	nameLen := int(data[9]) * 2
	header, payload := 24, 0
	if !a.Resident {
		header = 64
		if len(data) >= header && le.Uint64(data[16:24]) == 0 && a.Flags&(0x0001|0x8000) != 0 {
			header = 72
		}
	}
	if data[8] > 1 || len(data) < header {
		return Attribute{}, fmt.Errorf("invalid attribute form or header size")
	}
	if a.Resident {
		payload = int(le.Uint16(data[20:22]))
	} else {
		payload = int(le.Uint16(data[32:34]))
	}
	if payload < header || payload > len(data) {
		return Attribute{}, fmt.Errorf("attribute payload offset out of bounds")
	}
	if nameLen != 0 {
		o := int(le.Uint16(data[10:12]))
		if o < header || o%2 != 0 || o+nameLen > payload {
			return Attribute{}, fmt.Errorf("attribute name out of bounds")
		}
		var err error
		a.Name, err = decodeRecordName(data[o : o+nameLen])
		if err != nil {
			return Attribute{}, err
		}
	}
	if a.Resident {
		n := uint64(le.Uint32(data[16:20]))
		if n > uint64(len(data)-payload) {
			return Attribute{}, fmt.Errorf("resident value out of bounds")
		}
		a.Value = data[payload : payload+int(n)]
		a.AllocatedSize, a.DataSize, a.InitializedSize = n, n, n
	} else {
		a.FirstVCN, a.LastVCN = le.Uint64(data[16:24]), le.Uint64(data[24:32])
		if a.FirstVCN == 0 {
			a.AllocatedSize, a.DataSize, a.InitializedSize = le.Uint64(data[40:48]), le.Uint64(data[48:56]), le.Uint64(data[56:64])
		}
		empty := a.FirstVCN == 0 && a.LastVCN == ^uint64(0) && a.AllocatedSize == 0 && a.DataSize == 0
		if payload == len(data) || !empty && (a.LastVCN < a.FirstVCN || a.LastVCN == ^uint64(0)) ||
			a.InitializedSize > a.DataSize || a.Flags&(0x0001|0x8000) == 0 && a.DataSize > a.AllocatedSize {
			return Attribute{}, fmt.Errorf("invalid nonresident range or sizes")
		}
		a.MappingPairs = data[payload:]
	}
	return a, nil
}

type FileName struct {
	Parent    uint64
	Name      string
	Namespace uint8
}

func DecodeFileName(value []byte) (FileName, error) {
	if len(value) < 66 || value[65] > 3 || value[64] == 0 || 2*int(value[64]) > len(value)-66 {
		return FileName{}, fmt.Errorf("invalid FILE_NAME header or length")
	}
	name, err := decodeRecordName(value[66 : 66+2*int(value[64])])
	if err != nil {
		return FileName{}, err
	}
	return FileName{binary.LittleEndian.Uint64(value), name, value[65]}, nil
}

func decodeRecordName(raw []byte) (string, error) {
	units := make([]uint16, len(raw)/2)
	for i := range units {
		units[i] = binary.LittleEndian.Uint16(raw[2*i:])
	}
	for i := 0; i < len(units); i++ {
		switch unit := units[i]; {
		case unit == 0:
			return "", fmt.Errorf("unexpected NUL in NTFS name")
		case unit >= 0xd800 && unit <= 0xdbff:
			if i+1 >= len(units) || units[i+1] < 0xdc00 || units[i+1] > 0xdfff {
				return "", fmt.Errorf("invalid UTF-16 surrogate pair in NTFS name")
			}
			i++
		case unit >= 0xdc00 && unit <= 0xdfff:
			return "", fmt.Errorf("unexpected low UTF-16 surrogate in NTFS name")
		}
	}
	return string(utf16.Decode(units)), nil
}
