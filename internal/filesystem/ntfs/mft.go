package ntfs

import (
	"errors"
	"fmt"
	"io"

	"disk-recovery/internal/storage"
)

type MFT struct {
	stream                 *Stream
	volume                 *storage.View
	clusterSize            int64
	volumeClusters         uint64
	recordSize, sectorSize int64
	count                  uint64
	mirrorRecordZero       []byte
	UsedMirror             bool
}

func OpenMFT(volume *storage.View, g Geometry) (*MFT, error) {
	if volume == nil || !storage.ValidSectorSize(g.SectorSize) || g.TotalSectors <= 0 || g.TotalSectors > volume.Size()/g.SectorSize ||
		g.ClusterSize < g.SectorSize || g.ClusterSize > 2<<20 || g.ClusterSize&(g.ClusterSize-1) != 0 ||
		g.RecordSize < 512 || g.RecordSize > 64<<10 || g.RecordSize&(g.RecordSize-1) != 0 {
		return nil, errors.New("invalid MFT geometry")
	}
	bytes := g.TotalSectors * g.SectorSize
	if bytes < g.RecordSize || g.MFTCluster == 0 || g.MirrorCluster == 0 ||
		max(g.MFTCluster, g.MirrorCluster) > uint64((bytes-g.RecordSize)/g.ClusterSize) {
		return nil, errors.New("MFT bootstrap location exceeds volume bounds")
	}
	mft, err := bootstrapMFT(volume, g, g.MFTCluster)
	if err == nil {
		return mft, nil
	}
	mirror, mirrorErr := bootstrapMFT(volume, g, g.MirrorCluster)
	if mirrorErr != nil {
		return nil, fmt.Errorf("MFT bootstrap: %w; mirror bootstrap: %w", err, mirrorErr)
	}
	mirror.UsedMirror = true
	return mirror, nil
}

func bootstrapMFT(volume *storage.View, g Geometry, location uint64) (*MFT, error) {
	raw := make([]byte, g.RecordSize)
	if err := readExact(volume, raw, int64(location)*g.ClusterSize); err != nil {
		return nil, err
	}
	record, err := ParseRecord(raw, g.SectorSize)
	if err != nil {
		return nil, err
	}
	if record.Base != 0 || record.Flags&1 == 0 {
		return nil, errors.New("invalid MFT base record")
	}
	var data *Attribute
	for i := range record.Attributes {
		a := &record.Attributes[i]
		if a.Type == attributeListType {
			return nil, errors.New("bootstrapping MFT record 0 with an attribute list is unsupported")
		}
		if a.Type == 0x80 && a.Name == "" {
			if data != nil {
				return nil, errors.New("multiple unnamed MFT data attributes")
			}
			data = a
		}
	}
	if data == nil || data.Resident || data.Flags != 0 || data.FirstVCN != 0 ||
		data.InitializedSize < uint64(g.RecordSize)*6 || data.InitializedSize%uint64(g.RecordSize) != 0 ||
		data.InitializedSize > data.DataSize || data.DataSize > data.AllocatedSize {
		return nil, errors.New("invalid or unsupported MFT data stream")
	}
	runs, err := DecodeRuns(data.MappingPairs, 0, data.LastVCN, uint64(g.TotalSectors*g.SectorSize/g.ClusterSize))
	if err != nil {
		return nil, err
	}
	for _, run := range runs {
		if run.Sparse {
			return nil, errors.New("sparse MFT data is unsupported")
		}
	}
	cluster := uint64(g.ClusterSize)
	if len(runs) == 0 || runs[0].LCN != g.MFTCluster ||
		data.AllocatedSize%cluster != 0 || data.AllocatedSize/cluster != data.LastVCN+1 {
		return nil, errors.New("MFT run map disagrees with boot location or allocated size")
	}
	if location == g.MFTCluster && runs[0].Length*cluster < uint64(g.RecordSize) {
		return nil, errors.New("MFT record 0 is split across runs")
	}
	stream, err := NewStream(volume, runs, g.ClusterSize, data.DataSize, data.InitializedSize)
	if err != nil {
		return nil, err
	}
	mft := &MFT{stream: stream, volume: volume, clusterSize: g.ClusterSize, volumeClusters: uint64(g.TotalSectors * g.SectorSize / g.ClusterSize),
		recordSize: g.RecordSize, sectorSize: g.SectorSize, count: data.InitializedSize / uint64(g.RecordSize)}
	if location != g.MFTCluster {
		mft.mirrorRecordZero = raw
	}
	return mft, nil
}

func (m *MFT) Count() uint64 { return m.count }

func (m *MFT) ReadRecord(id uint64) (Record, error) {
	if id >= m.count {
		return Record{}, fmt.Errorf("MFT record %d is outside initialized data", id)
	}
	if id == 0 && m.mirrorRecordZero != nil {
		return ParseRecord(m.mirrorRecordZero, m.sectorSize)
	}
	raw := make([]byte, m.recordSize)
	if err := readExact(m.stream, raw, int64(id)*m.recordSize); err != nil {
		return Record{}, err
	}
	return ParseRecord(raw, m.sectorSize)
}

func readExact(src io.ReaderAt, p []byte, off int64) error {
	n, err := src.ReadAt(p, off)
	if n == len(p) && (err == nil || err == io.EOF) {
		return nil
	}
	if err == nil {
		return io.ErrUnexpectedEOF
	}
	return err
}
