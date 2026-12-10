package partition

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"unicode/utf16"
)

const maxGPTArrayBytes = 8 << 20
const maxGPTEntries = 16384

type gptCopy struct {
	id          [16]byte
	hash        [32]byte
	first, last uint64
	count, size uint64
	partitions  []Partition
}

func (d decoder) gpt(ctx context.Context) (Table, error) {
	if d.blocks < 6 {
		return Table{}, errors.New("disk is too small for GPT metadata")
	}
	primary, primaryErr := d.readGPT(ctx, 1, d.blocks-1)
	backup, backupErr := d.readGPT(ctx, d.blocks-1, 1)
	if err := ctx.Err(); err != nil {
		return Table{}, err
	}
	table := Table{Scheme: "gpt", SectorSize: d.sector}
	switch {
	case primaryErr != nil && backupErr != nil:
		return Table{}, fmt.Errorf("primary GPT: %w; backup GPT: %w", primaryErr, backupErr)
	case primaryErr != nil:
		table.Partitions = backup.partitions
		table.Diagnostics = []string{fmt.Sprintf("using backup GPT: primary GPT failed validation: %v", primaryErr)}
	case backupErr != nil:
		table.Partitions = primary.partitions
		table.Diagnostics = []string{fmt.Sprintf("backup GPT failed validation: %v", backupErr)}
	default:
		if primary.id != backup.id || primary.hash != backup.hash || primary.first != backup.first ||
			primary.last != backup.last || primary.count != backup.count || primary.size != backup.size {
			return Table{}, errors.New("primary and backup GPT disagree")
		}
		table.Partitions = primary.partitions
	}
	return table, nil
}

func (d decoder) readGPT(ctx context.Context, lba, alternate uint64) (gptCopy, error) {
	header := make([]byte, d.sector)
	if err := d.read(ctx, header, int64(lba)*d.sector); err != nil {
		return gptCopy{}, err
	}
	le := binary.LittleEndian
	length := le.Uint32(header[12:16])
	if string(header[:8]) != "EFI PART" || le.Uint32(header[8:12]) != 0x00010000 ||
		length < 92 || int64(length) > d.sector || le.Uint32(header[20:24]) != 0 {
		return gptCopy{}, fmt.Errorf("invalid GPT header at LBA %d", lba)
	}
	checksum := le.Uint32(header[16:20])
	clear(header[16:20])
	if crc32.ChecksumIEEE(header[:length]) != checksum {
		return gptCopy{}, fmt.Errorf("GPT header CRC mismatch at LBA %d", lba)
	}
	if le.Uint64(header[24:32]) != lba || le.Uint64(header[32:40]) != alternate {
		return gptCopy{}, errors.New("invalid GPT header locations")
	}
	g := gptCopy{
		id:    [16]byte(header[56:72]),
		first: le.Uint64(header[40:48]), last: le.Uint64(header[48:56]),
		count: uint64(le.Uint32(header[80:84])), size: uint64(le.Uint32(header[84:88])),
	}
	if g.id == [16]byte{} || g.first < 3 || g.first > g.last || g.last >= d.blocks-2 {
		return gptCopy{}, errors.New("invalid GPT usable range or disk GUID")
	}
	if g.count == 0 || g.count > maxGPTEntries || g.size < 128 || g.size&(g.size-1) != 0 ||
		g.size > maxGPTArrayBytes/g.count {
		return gptCopy{}, errors.New("invalid or unsupported GPT partition entry array dimensions")
	}
	arrayBytes := g.count * g.size
	arrayBlocks := (arrayBytes + uint64(d.sector) - 1) / uint64(d.sector)
	arrayLBA := le.Uint64(header[72:80])
	if lba == 1 {
		if arrayLBA <= lba || arrayLBA >= g.first || arrayBlocks > g.first-arrayLBA {
			return gptCopy{}, errors.New("primary GPT entry array overlaps usable space or metadata")
		}
	} else if arrayLBA <= g.last || arrayLBA >= lba || arrayBlocks > lba-arrayLBA {
		return gptCopy{}, errors.New("backup GPT entry array overlaps usable space or metadata")
	}
	data := make([]byte, arrayBytes)
	if err := d.read(ctx, data, int64(arrayLBA)*d.sector); err != nil {
		return gptCopy{}, err
	}
	if crc32.ChecksumIEEE(data) != le.Uint32(header[88:92]) {
		return gptCopy{}, fmt.Errorf("GPT entry array CRC mismatch at LBA %d", arrayLBA)
	}
	g.hash = sha256.Sum256(data)
	g.partitions = make([]Partition, 0)
	seen := make(map[[16]byte]bool)
	for i := uint64(0); i < g.count; i++ {
		entry := data[i*g.size : (i+1)*g.size]
		if [16]byte(entry[:16]) == [16]byte{} {
			continue
		}
		id := [16]byte(entry[16:32])
		first, last := le.Uint64(entry[32:40]), le.Uint64(entry[40:48])
		if id == [16]byte{} || seen[id] || first < g.first || last > g.last || first > last {
			return gptCopy{}, fmt.Errorf("invalid GUID or extent for GPT entry %d", i+1)
		}
		seen[id] = true
		name, err := gptName(entry[56:128])
		if err != nil {
			return gptCopy{}, fmt.Errorf("GPT entry %d: %w", i+1, err)
		}
		kind := fmt.Sprintf("%08x-%04x-%04x-%x-%x", le.Uint32(entry[:4]), le.Uint16(entry[4:6]),
			le.Uint16(entry[6:8]), entry[8:10], entry[10:16])
		p := d.entry(int(i+1), first, last-first+1, kind)
		p.Name = name
		g.partitions = append(g.partitions, p)
	}
	return g, validateOverlaps(g.partitions)
}

func gptName(raw []byte) (string, error) {
	var name [36]uint16
	n := 0
	for n < len(name) {
		unit := binary.LittleEndian.Uint16(raw[n*2:])
		if unit == 0 {
			break
		}
		name[n] = unit
		n++
	}
	for i := 0; i < n; i++ {
		switch unit := name[i]; {
		case unit >= 0xd800 && unit <= 0xdbff:
			if i+1 >= n || name[i+1] < 0xdc00 || name[i+1] > 0xdfff {
				return "", errors.New("invalid UTF-16 partition name")
			}
			i++
		case unit >= 0xdc00 && unit <= 0xdfff:
			return "", errors.New("invalid UTF-16 partition name")
		}
	}
	return string(utf16.Decode(name[:n])), nil
}
