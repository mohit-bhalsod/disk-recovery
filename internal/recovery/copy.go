// Package recovery copies validated file streams.
package recovery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
)

type Result struct {
	Written int64  `json:"written_bytes"`
	SHA256  string `json:"sha256,omitempty"`
}

type ReadFailure struct {
	Offset int64 `json:"offset_bytes"`
	Length int64 `json:"length_bytes"`
	Cause  error `json:"-"`
}

func (e *ReadFailure) Error() string {
	return fmt.Sprintf("read file at logical byte %d for %d bytes: %v", e.Offset, e.Length, e.Cause)
}

func (e *ReadFailure) Unwrap() error { return e.Cause }

// Copy writes exactly size bytes. A failed read never gets replaced by zeros.
func Copy(ctx context.Context, src io.ReaderAt, size int64, dst io.Writer) (Result, error) {
	var result Result
	if size < 0 {
		return result, fmt.Errorf("invalid recovery size %d", size)
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	h := sha256.New()
	buf := make([]byte, min(size, 1<<20))
	for result.Written < size {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		start := result.Written
		block := buf[:min(int64(len(buf)), size-start)]
		n, err := src.ReadAt(block, start)
		if n != len(block) || err != nil && err != io.EOF {
			if err == nil {
				err = io.ErrUnexpectedEOF
			}
			if n < 0 || n >= len(block) {
				n = 0
			}
			return result, &ReadFailure{Offset: start + int64(n), Length: int64(len(block) - n), Cause: err}
		}
		n, err = dst.Write(block)
		if n < 0 || n > len(block) {
			return result, fmt.Errorf("invalid write count at logical byte %d", start)
		}
		result.Written += int64(n)
		if err != nil {
			return result, fmt.Errorf("write file at logical byte %d: %w", start, err)
		}
		if n != len(block) {
			return result, io.ErrShortWrite
		}
		_, _ = h.Write(block)
	}
	result.SHA256 = hex.EncodeToString(h.Sum(nil))
	return result, nil
}
