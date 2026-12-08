package storage

import (
	"bytes"
	"errors"
	"io"
	"testing"
	"unsafe"
)

func TestReadAligned(t *testing.T) {
	const sector = 4096
	source := make([]byte, 2*MaxSectorSize)
	for i := range source {
		source[i] = byte(i % 251)
	}
	data := bytes.NewReader(source)
	calls := 0
	read := readerAtFunc(func(p []byte, off int64) (int, error) {
		calls++
		if off%sector != 0 || len(p)%sector != 0 || len(p) > MaxSectorSize || off+int64(len(p)) > int64(len(source)) {
			t.Fatalf("invalid aligned read at %d for %d bytes", off, len(p))
		}
		if uintptr(unsafe.Pointer(&p[0]))%sector != 0 {
			t.Fatal("unaligned buffer")
		}
		return data.ReadAt(p, off)
	})
	buf := make([]byte, len(source))
	n, err := readAligned(read, buf, 123, int64(len(source)), sector)
	if n != len(source)-123 || !errors.Is(err, io.EOF) || calls != 2 || !bytes.Equal(buf[:n], source[123:]) {
		t.Fatalf("aligned read returned %d bytes, %d calls, error %v", n, calls, err)
	}
}

func TestReadAlignedShortPrefix(t *testing.T) {
	read := readerAtFunc(func(p []byte, _ int64) (int, error) {
		copy(p, "abcdefgh")
		return 8, nil
	})
	buf := bytes.Repeat([]byte{'?'}, 10)
	n, err := readAligned(read, buf, 5, 512, 512)
	if n != 3 || !errors.Is(err, io.ErrUnexpectedEOF) || string(buf) != "fgh???????" {
		t.Fatalf("aligned read returned %q, %d, %v", buf, n, err)
	}
}
