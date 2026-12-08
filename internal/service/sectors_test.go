package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"testing"
)

type fixture struct{ *bytes.Reader }

func (f fixture) SectorSize() int64 { return 512 }
func (f fixture) Close() error      { return nil }

func TestReadSectorsReportsPartialRange(t *testing.T) {
	src := fixture{bytes.NewReader(make([]byte, 513))}
	n, err := ReadSectors(t.Context(), src, 0, 3, func(_ int64, _ []byte) error { return nil })
	var failed *SectorReadError
	if n != 513 || !errors.Is(err, io.EOF) || !errors.As(err, &failed) {
		t.Fatalf("read %d bytes, error %v", n, err)
	}
	if failed.Start != 513 || failed.End != 1024 || failed.RequestedEnd != 1536 {
		t.Fatalf("wrong failed range: %+v", failed)
	}
}

func TestReadSectorsCancellationAndOverflow(t *testing.T) {
	src := fixture{bytes.NewReader(make([]byte, 1024))}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	n, err := ReadSectors(ctx, src, 0, 2, func(_ int64, _ []byte) error {
		cancel()
		return nil
	})
	if n != 512 || !errors.Is(err, context.Canceled) {
		t.Fatalf("read %d bytes, error %v", n, err)
	}
	n, err = ReadSectors(t.Context(), src, math.MaxInt64/512, 1, func(_ int64, _ []byte) error {
		t.Fatal("invalid range produced output")
		return nil
	})
	if n != 0 || !errors.Is(err, ErrSectorRange) {
		t.Fatalf("read %d bytes, error %v", n, err)
	}
}
