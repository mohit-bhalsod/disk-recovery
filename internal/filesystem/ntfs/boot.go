// Package ntfs reads NTFS metadata from bounded, read-only volumes.
package ntfs

import (
	"encoding/binary"
	"fmt"
	"io"

	"disk-recovery/internal/storage"
)

type Geometry struct {
	SectorSize    int64  `json:"sector_bytes"`
	ClusterSize   int64  `json:"cluster_bytes"`
	TotalSectors  int64  `json:"total_sectors"`
	RecordSize    int64  `json:"mft_record_bytes"`
	MFTCluster    uint64 `json:"mft_cluster"`
	MirrorCluster uint64 `json:"mft_mirror_cluster"`
	UsedBackup    bool   `json:"used_backup_boot,omitempty"`
}

// ReadBoot validates the primary boot sector relative to a bounded volume.
func ReadBoot(volume *storage.View) (Geometry, error) {
	return readBootAt(volume, 0)
}

// ReadBootWithFallback tries the last logical sector of the bounded volume
// after a primary failure. expectedSector must come from the source or an
// explicit image sector size. The damaged boot cannot supply either bound.
func ReadBootWithFallback(volume *storage.View, expectedSector int64) (Geometry, error) {
	primary, primaryErr := ReadBoot(volume)
	if primaryErr == nil {
		return primary, nil
	}
	if volume == nil || !storage.ValidSectorSize(expectedSector) || volume.Size()/expectedSector < 2 ||
		volume.Size()%expectedSector != 0 {
		return Geometry{}, fmt.Errorf("primary NTFS boot: %w; cannot locate backup from volume bounds", primaryErr)
	}
	offset := volume.Size() - expectedSector
	backup, err := readBootAt(volume, offset)
	if err != nil {
		return Geometry{}, fmt.Errorf("primary NTFS boot: %w; backup at byte %d: %w", primaryErr, offset, err)
	}
	// Modern NTFS excludes the backup sector from its recorded sector count.
	// Require the candidate's geometry to independently place it at this byte.
	if backup.SectorSize != expectedSector || backup.TotalSectors != offset/expectedSector {
		return Geometry{}, fmt.Errorf("primary NTFS boot: %w; backup geometry disagrees with volume bounds at byte %d", primaryErr, offset)
	}
	backup.UsedBackup = true
	return backup, nil
}

func readBootAt(volume *storage.View, offset int64) (Geometry, error) {
	if volume == nil {
		return Geometry{}, fmt.Errorf("missing bounded NTFS volume")
	}
	var boot [512]byte
	if n, err := volume.ReadAt(boot[:], offset); n != len(boot) || err != nil {
		if err == nil {
			err = io.ErrUnexpectedEOF
		}
		return Geometry{}, fmt.Errorf("read NTFS boot sector: %w", err)
	}
	return parseBoot(boot[:], volume.Size())
}

func parseBoot(boot []byte, size int64) (Geometry, error) {
	if len(boot) < 512 || string(boot[3:11]) != "NTFS    " || boot[510] != 0x55 || boot[511] != 0xaa {
		return Geometry{}, fmt.Errorf("invalid NTFS boot signature")
	}
	le := binary.LittleEndian
	sector := int64(le.Uint16(boot[11:13]))
	total := le.Uint64(boot[40:48])
	if !storage.ValidSectorSize(sector) || size < sector || total == 0 || total > uint64(size/sector) {
		return Geometry{}, fmt.Errorf("invalid or truncated NTFS sector geometry")
	}
	spc := int64(boot[13])
	if spc >= 0xf4 {
		spc = 1 << (256 - spc)
	}
	if spc == 0 || spc&(spc-1) != 0 || sector*spc > 2<<20 {
		return Geometry{}, fmt.Errorf("unsupported NTFS cluster geometry")
	}
	cluster, volumeBytes := sector*spc, int64(total)*sector
	encoded := int64(int8(boot[64]))
	var record int64
	switch {
	case encoded >= -16 && encoded < 0:
		record = 1 << -encoded
	case encoded > 0:
		record = encoded * cluster
	}
	if record < 512 || record > 64<<10 || record&(record-1) != 0 || record > volumeBytes {
		return Geometry{}, fmt.Errorf("invalid or unsupported NTFS MFT record size encoding %d", encoded)
	}
	mft, mirror := le.Uint64(boot[48:56]), le.Uint64(boot[56:64])
	lastStart := uint64((volumeBytes - record) / cluster)
	if mft == 0 || mirror == 0 || mft == mirror || mft > lastStart || mirror > lastStart {
		return Geometry{}, fmt.Errorf("invalid NTFS MFT or MFT mirror location")
	}
	a, b := int64(mft)*cluster, int64(mirror)*cluster
	if max(a, b)-min(a, b) < record {
		return Geometry{}, fmt.Errorf("NTFS MFT and mirror records overlap")
	}
	return Geometry{
		SectorSize: sector, ClusterSize: cluster, TotalSectors: int64(total),
		RecordSize: record, MFTCluster: mft, MirrorCluster: mirror,
	}, nil
}
