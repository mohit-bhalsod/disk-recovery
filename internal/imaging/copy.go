// Package imaging copies bounded source reads and records exactly which bytes
// were missing. Destination creation and platform checks are separate.
package imaging

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"disk-recovery/internal/storage"
)

const (
	chunkSize   = 1 << 20
	sectorTries = 3
)

type Output interface {
	io.Writer
	Sync() error
}

type Options struct {
	SourceDisk uint32
	OutputPath string
	Salvage    bool
	Progress   func(written, total int64)
}

type Summary struct {
	Written    int64 `json:"written_bytes"`
	ZeroFilled int64 `json:"zero_filled_bytes"`
}

type UnreadableRange struct {
	Offset int64
	Length int64
	Cause  error
}

func (e *UnreadableRange) Error() string {
	return fmt.Sprintf("unreadable byte range [%d, %d): %v", e.Offset, e.Offset+e.Length, e.Cause)
}

func (e *UnreadableRange) Unwrap() error { return e.Cause }

// Copy writes an image and a JSON Lines map. A map without a terminal summary
// is incomplete. Callers must supply newly created, verified outputs.
func Copy(ctx context.Context, src storage.Reader, image, mapFile Output, opt Options) (Summary, error) {
	size, sector := src.Size(), src.SectorSize()
	if !storage.ValidSectorSize(sector) || size <= 0 || size%sector != 0 {
		return Summary{}, errors.New("invalid source geometry for imaging")
	}
	enc := json.NewEncoder(mapFile)
	header := struct {
		Kind         string `json:"kind"`
		Version      int    `json:"version"`
		SourceDisk   uint32 `json:"source_disk"`
		OutputPath   string `json:"image_path"`
		ExpectedSize int64  `json:"expected_bytes"`
		SectorSize   int64  `json:"logical_sector_bytes"`
		Salvage      bool   `json:"salvage"`
	}{"header", 1, opt.SourceDisk, opt.OutputPath, size, sector, opt.Salvage}
	if err := enc.Encode(header); err != nil {
		return Summary{}, fmt.Errorf("write image map header: %w", err)
	}
	if err := mapFile.Sync(); err != nil {
		return Summary{}, fmt.Errorf("sync image map header: %w", err)
	}
	summary, copyErr := copyChunks(ctx, src, image, enc, mapFile.Sync, opt)
	if err := image.Sync(); err != nil {
		copyErr = errors.Join(copyErr, fmt.Errorf("sync image: %w", err))
	}
	status, detail := "complete", ""
	switch {
	case copyErr != nil:
		status, detail = "incomplete", copyErr.Error()
	case summary.ZeroFilled > 0:
		status = "partial"
	}
	record := struct {
		Kind   string `json:"kind"`
		Status string `json:"status"`
		Summary
		Error string `json:"error,omitempty"`
	}{"summary", status, summary, detail}
	if err := enc.Encode(record); err != nil {
		return summary, errors.Join(copyErr, fmt.Errorf("write image map summary: %w", err))
	}
	if err := mapFile.Sync(); err != nil {
		return summary, errors.Join(copyErr, fmt.Errorf("sync image map: %w", err))
	}
	return summary, copyErr
}

func copyChunks(ctx context.Context, src storage.Reader, image io.Writer, enc *json.Encoder, syncMap func() error, opt Options) (Summary, error) {
	var summary Summary
	buf := make([]byte, min(int64(chunkSize), src.Size()))
	size, sector := src.Size(), src.SectorSize()
	write := func(p []byte, zero bool) error {
		n, err := image.Write(p)
		if n < 0 || n > len(p) {
			return fmt.Errorf("invalid image write count %d at byte %d", n, summary.Written)
		}
		summary.Written += int64(n)
		if zero {
			summary.ZeroFilled += int64(n)
		}
		if err == nil && n != len(p) {
			err = io.ErrShortWrite
		}
		if err != nil {
			return fmt.Errorf("write image at byte %d: %w", summary.Written, err)
		}
		return nil
	}
	for summary.Written < size {
		if err := ctx.Err(); err != nil {
			return summary, err
		}
		chunk := buf[:min(int64(len(buf)), size-summary.Written)]
		end := summary.Written + int64(len(chunk))
		n, readErr := readPrefix(src, chunk, summary.Written)
		if n > 0 {
			if err := write(chunk[:n], false); err != nil {
				return summary, err
			}
		}
		if readErr != nil {
			for summary.Written < end {
				offset := summary.Written
				block := buf[:min(sector-offset%sector, end-offset)]
				n, readErr := retryRead(ctx, src, block, offset)
				if n > 0 {
					if err := write(block[:n], false); err != nil {
						return summary, err
					}
				}
				if readErr == nil {
					continue
				}
				if err := ctx.Err(); err != nil {
					return summary, err
				}
				missing := block[n:]
				gap := &UnreadableRange{summary.Written, int64(len(missing)), readErr}
				event := struct {
					Kind       string `json:"kind"`
					Offset     int64  `json:"offset_bytes"`
					Length     int64  `json:"length_bytes"`
					Action     string `json:"action"`
					Diagnostic string `json:"error"`
				}{"unreadable", gap.Offset, gap.Length, "abort", gap.Cause.Error()}
				if opt.Salvage {
					event.Action = "zero_fill"
				}
				if err := enc.Encode(event); err != nil {
					return summary, errors.Join(gap, fmt.Errorf("write unreadable range to image map: %w", err))
				}
				if !opt.Salvage {
					return summary, gap
				}
				// Persist the gap before sending replacement bytes to the image.
				if err := syncMap(); err != nil {
					return summary, errors.Join(gap, fmt.Errorf("sync unreadable range to image map: %w", err))
				}
				clear(missing)
				if err := write(missing, true); err != nil {
					return summary, err
				}
			}
		}
		if opt.Progress != nil {
			opt.Progress(summary.Written, size)
		}
	}
	return summary, nil
}

func readPrefix(src io.ReaderAt, p []byte, off int64) (int, error) {
	n, err := src.ReadAt(p, off)
	switch {
	case n < 0 || n > len(p):
		return 0, fmt.Errorf("invalid read count %d at byte %d", n, off)
	case n == len(p) && err != nil && err != io.EOF:
		return 0, err
	case n == len(p):
		return n, nil
	case err == nil:
		return n, io.ErrUnexpectedEOF
	default:
		return n, err
	}
}

func retryRead(ctx context.Context, src io.ReaderAt, p []byte, off int64) (int, error) {
	var got int
	var last error
	for range sectorTries {
		if err := ctx.Err(); err != nil {
			return got, err
		}
		n, err := readPrefix(src, p[got:], off+int64(got))
		got += n
		if err == nil {
			return got, nil
		}
		last = err
	}
	return got, last
}
