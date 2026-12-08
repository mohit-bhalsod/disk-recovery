package storage

import (
	"bytes"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"testing"
)

type readerAtFunc func([]byte, int64) (int, error)

func (f readerAtFunc) ReadAt(p []byte, off int64) (int, error) { return f(p, off) }

type testReader struct {
	io.ReaderAt
	size int64
}

func (r testReader) Size() int64       { return r.size }
func (r testReader) SectorSize() int64 { return 512 }
func (r testReader) Close() error      { return nil }

func TestImageAndViewBounds(t *testing.T) {
	path := filepath.Join(t.TempDir(), "synthetic.img")
	if err := os.WriteFile(path, []byte("0123456789"), 0600); err != nil {
		t.Fatal(err)
	}
	src, err := OpenImage(path, 4096)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	if src.Size() != 10 || src.SectorSize() != 4096 {
		t.Fatalf("image size %d, sector size %d", src.Size(), src.SectorSize())
	}
	view, err := NewView(src, 2, 5)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		reader io.ReaderAt
		offset int64
		length int
		want   string
		err    error
	}{
		{"image exact end", src, 7, 3, "789", nil},
		{"image crosses end", src, 8, 3, "89", io.EOF},
		{"view exact end", view, 2, 3, "456", nil},
		{"view crosses end", view, 4, 3, "6", io.EOF},
		{"view at end", view, 5, 1, "", io.EOF},
		{"view far past end", view, math.MaxInt64, 3, "", io.EOF},
		{"negative offset", view, -1, 1, "", ErrReadOffset},
		{"empty read", view, 5, 0, "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := make([]byte, tc.length)
			n, err := tc.reader.ReadAt(p, tc.offset)
			if !errors.Is(err, tc.err) || n != len(tc.want) || string(p[:n]) != tc.want {
				t.Fatalf("ReadAt = %q, %d, %v; want %q, %d, %v", p[:n], n, err, tc.want, len(tc.want), tc.err)
			}
		})
	}
	if _, err := OpenImage(filepath.Dir(path), 512); err == nil {
		t.Fatal("opened directory as image")
	}
	if _, err := OpenImage(path, 513); err == nil {
		t.Fatal("accepted invalid logical sector size")
	}
}

func TestViewOverflowAndShortRead(t *testing.T) {
	short := readerAtFunc(func(p []byte, off int64) (int, error) {
		if off != math.MaxInt64-2 || len(p) != 2 {
			t.Fatalf("unexpected parent read at %d for %d bytes", off, len(p))
		}
		p[0] = 'x'
		return 1, nil
	})
	src := testReader{ReaderAt: short, size: math.MaxInt64}
	for _, pair := range [][2]int64{{-1, 0}, {0, -1}, {1, math.MaxInt64}, {math.MaxInt64, 1}} {
		if _, err := NewView(src, pair[0], pair[1]); err == nil {
			t.Fatalf("accepted invalid view %v", pair)
		}
	}
	view, err := NewView(src, math.MaxInt64-2, 2)
	if err != nil {
		t.Fatal(err)
	}
	buf := bytes.Repeat([]byte{'?'}, 3)
	n, err := view.ReadAt(buf, 0)
	if n != 1 || !errors.Is(err, io.ErrUnexpectedEOF) || string(buf) != "x??" {
		t.Fatalf("ReadAt = %q, %d, %v", buf, n, err)
	}
}
