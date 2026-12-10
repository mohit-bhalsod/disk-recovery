package ntfs

import (
	"fmt"
	"io"
	"math"
	"slices"
	"sort"

	"disk-recovery/internal/storage"
)

const maxRuns = 32768

// Run maps a contiguous range of virtual clusters to disk clusters or zeros.
type Run struct {
	VCN, Length, LCN uint64
	Sparse           bool
}

// DecodeRuns decodes one attribute extent, whose final VCN is inclusive.
func DecodeRuns(pairs []byte, firstVCN, lastVCN, volumeClusters uint64) ([]Run, error) {
	if firstVCN > lastVCN || lastVCN == math.MaxUint64 || volumeClusters == 0 {
		return nil, fmt.Errorf("invalid mapping-pair bounds")
	}
	var runs []Run
	var previous uint64
	vcn, end := firstVCN, lastVCN+1
	for len(pairs) > 0 {
		header := pairs[0]
		pairs = pairs[1:]
		if header == 0 {
			if vcn != end {
				return nil, fmt.Errorf("mapping pairs end at VCN %d, expected %d", vcn, end)
			}
			return runs, nil
		}
		width, deltaWidth := int(header&15), int(header>>4)
		if len(runs) == maxRuns || width == 0 || width > 8 || deltaWidth > 8 || width+deltaWidth > len(pairs) {
			return nil, fmt.Errorf("invalid mapping pair at VCN %d", vcn)
		}
		length := packedUint(pairs[:width])
		if length == 0 || length > end-vcn {
			return nil, fmt.Errorf("invalid run length %d at VCN %d", length, vcn)
		}
		run := Run{VCN: vcn, Length: length, Sparse: deltaWidth == 0}
		if !run.Sparse {
			delta := pairs[width : width+deltaWidth]
			bits := packedUint(delta)
			if delta[len(delta)-1]&0x80 != 0 {
				bits |= ^uint64(0) << (8 * deltaWidth)
				magnitude := -bits
				if magnitude > previous {
					return nil, fmt.Errorf("negative LCN at VCN %d", vcn)
				}
				run.LCN = previous - magnitude
			} else {
				if bits > math.MaxUint64-previous {
					return nil, fmt.Errorf("LCN overflow at VCN %d", vcn)
				}
				run.LCN = previous + bits
			}
			if run.LCN >= volumeClusters || length > volumeClusters-run.LCN {
				return nil, fmt.Errorf("run at VCN %d exceeds the NTFS volume", vcn)
			}
			previous = run.LCN
		}
		runs = append(runs, run)
		vcn += length
		pairs = pairs[width+deltaWidth:]
	}
	return nil, fmt.Errorf("mapping pairs are missing their terminator")
}

func packedUint(p []byte) uint64 {
	var n uint64
	for i, b := range p {
		n |= uint64(b) << (8 * i)
	}
	return n
}

// Stream provides bounded access to validated, ordinary nonresident data.
type Stream struct {
	volume            *storage.View
	runs              []Run
	cluster           uint64
	size, initialized int64
}

func NewStream(volume *storage.View, runs []Run, clusterSize int64, dataSize, initializedSize uint64) (*Stream, error) {
	if volume == nil || clusterSize < 512 || clusterSize > 2<<20 || clusterSize&(clusterSize-1) != 0 ||
		dataSize > math.MaxInt64 || initializedSize > dataSize || len(runs) > maxRuns {
		return nil, fmt.Errorf("invalid NTFS stream geometry")
	}
	cluster := uint64(clusterSize)
	volumeClusters := uint64(volume.Size()) / cluster
	var end uint64
	for _, run := range runs {
		if run.VCN != end || run.Length == 0 || run.Length > math.MaxInt64/cluster-end {
			return nil, fmt.Errorf("invalid stream run at VCN %d", run.VCN)
		}
		if !run.Sparse && (run.LCN >= volumeClusters || run.Length > volumeClusters-run.LCN) {
			return nil, fmt.Errorf("stream run at VCN %d exceeds the NTFS volume", run.VCN)
		}
		end += run.Length
	}
	if dataSize > end*cluster {
		return nil, fmt.Errorf("stream runs do not cover the logical data size")
	}
	return &Stream{volume, slices.Clone(runs), cluster, int64(dataSize), int64(initializedSize)}, nil
}

func (s *Stream) Size() int64 { return s.size }

func (s *Stream) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, storage.ErrReadOffset
	}
	if len(p) == 0 {
		return 0, nil
	}
	if off >= s.size {
		return 0, io.EOF
	}
	want := min(int64(len(p)), s.size-off)
	vcn := uint64(off) / s.cluster
	index := sort.Search(len(s.runs), func(i int) bool {
		return s.runs[i].VCN+s.runs[i].Length > vcn
	})
	var done int64
	for done < want && off < s.initialized {
		run := s.runs[index]
		runStart := run.VCN * s.cluster
		runEnd := (run.VCN + run.Length) * s.cluster
		length := min(want-done, s.initialized-off, int64(runEnd)-off)
		buf := p[done : done+length]
		if run.Sparse {
			clear(buf)
		} else {
			physical := run.LCN*s.cluster + (uint64(off) - runStart)
			n, err := s.volume.ReadAt(buf, int64(physical))
			if err != nil {
				return int(done) + n, fmt.Errorf("read NTFS stream at byte %d: %w", off, err)
			}
		}
		done += length
		off += length
		index++
	}
	clear(p[done:want])
	if want < int64(len(p)) {
		return int(want), io.EOF
	}
	return int(want), nil
}
