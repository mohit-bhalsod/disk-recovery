package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"

	"disk-recovery/internal/storage"
)

const MaxSectorCount = 16

var ErrSectorRange = errors.New("invalid sector range")

// SectorReadError identifies the failing read and any remainder skipped.
// Offsets are in bytes and End and RequestedEnd are exclusive.
type SectorReadError struct {
	Start, End, RequestedEnd int64
	Cause                    error
}

func (e *SectorReadError) Error() string {
	message := fmt.Sprintf("read failed at byte %d: %v", e.Start, e.Cause)
	if e.Start < e.End {
		message = fmt.Sprintf("unreadable byte range [%d, %d): %v", e.Start, e.End, e.Cause)
	}
	if e.End < e.RequestedEnd {
		message += fmt.Sprintf("; byte range [%d, %d) was not read", e.End, e.RequestedEnd)
	}
	return message
}

func (e *SectorReadError) Unwrap() error { return e.Cause }

// ReadSectors emits at most MaxSectorCount sectors. It stops at the first read
// error, emitting any bytes actually read. The callback borrows data until it returns.
func ReadSectors(ctx context.Context, src storage.Reader, start, count int64, emit func(offset int64, data []byte) error) (int64, error) {
	sector := src.SectorSize()
	if !storage.ValidSectorSize(sector) {
		return 0, fmt.Errorf("source reported unsupported logical sector size %d", sector)
	}
	if start < 0 || count < 1 || count > MaxSectorCount || start > math.MaxInt64/sector-count {
		return 0, fmt.Errorf("%w: start %d, count %d, sector size %d", ErrSectorRange, start, count, sector)
	}
	first, end := start*sector, (start+count)*sector
	buf := make([]byte, sector)
	var emitted int64
	for offset := first; offset < end; offset += sector {
		if err := ctx.Err(); err != nil {
			return emitted, fmt.Errorf("sector read stopped before byte range [%d, %d): %w", offset, end, err)
		}
		n, err := src.ReadAt(buf, offset)
		if n < 0 || n > len(buf) {
			n, err = 0, fmt.Errorf("invalid read count returned by source at byte %d", offset)
		}
		if n > 0 {
			if outputErr := emit(offset, buf[:n]); outputErr != nil {
				return emitted, fmt.Errorf("write sector output: %w", outputErr)
			}
			emitted += int64(n)
		}
		if n < len(buf) && err == nil {
			err = io.ErrUnexpectedEOF
		}
		if err != nil {
			return emitted, &SectorReadError{
				Start: offset + int64(n), End: offset + sector, RequestedEnd: end, Cause: err,
			}
		}
	}
	return emitted, nil
}
