// Package storage provides bounded, read-only access to images and devices.
package storage

import (
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
)

const (
	DefaultImageSectorSize = 512
	MaxSectorSize          = 64 * 1024
)

var (
	ErrReadOffset          = errors.New("negative read offset")
	ErrUnsupportedPlatform = errors.New("physical disk access is available only on Windows")
)

type Reader interface {
	io.ReaderAt
	io.Closer
	Size() int64
	SectorSize() int64
}

// ValidSectorSize reports whether a logical or physical sector size is supported.
func ValidSectorSize(size int64) bool {
	return size >= 512 && size <= MaxSectorSize && size&(size-1) == 0
}

// View is a bounded byte range. It borrows its parent, which the caller closes.
type View struct {
	parent       io.ReaderAt
	base, length int64
}

func NewView(parent Reader, offset, length int64) (*View, error) {
	size := parent.Size()
	if offset < 0 || length < 0 || size < 0 || offset > size || length > size-offset {
		return nil, fmt.Errorf("range at byte %d with length %d exceeds source size %d", offset, length, size)
	}
	return &View{parent: parent, base: offset, length: length}, nil
}

func (v *View) Size() int64 { return v.length }

func (v *View) ReadAt(p []byte, off int64) (int, error) {
	window, err := readWindow(p, off, v.length)
	if err != nil || len(window) == 0 {
		return 0, err
	}
	n, err := v.parent.ReadAt(window, v.base+off)
	return readResult(n, len(window), len(p), err)
}

type image struct {
	*View
	file   *os.File
	sector int64
}

func (i *image) SectorSize() int64 { return i.sector }
func (i *image) Close() error      { return i.file.Close() }

func OpenImage(path string, sector int64) (Reader, error) {
	if !ValidSectorSize(sector) {
		return nil, fmt.Errorf("invalid image sector size %d", sector)
	}
	if runtime.GOOS == "windows" {
		normalized := strings.ReplaceAll(path, "/", "\\")
		if strings.HasPrefix(normalized, `\\.\`) || strings.HasPrefix(normalized, `\\?\`) || strings.HasPrefix(normalized, `\??\`) {
			return nil, fmt.Errorf("image path %q uses a Windows device namespace", path)
		}
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("image %q must be a regular file", path)
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	info, err = file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	if !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, fmt.Errorf("image %q changed while opening", path)
	}
	return &image{
		View:   &View{parent: file, length: info.Size()},
		file:   file,
		sector: sector,
	}, nil
}

func readWindow(p []byte, off, size int64) ([]byte, error) {
	switch {
	case off < 0:
		return nil, ErrReadOffset
	case len(p) == 0:
		return p, nil
	case off >= size:
		return nil, io.EOF
	case int64(len(p)) > size-off:
		return p[:size-off], nil
	default:
		return p, nil
	}
}

func readResult(n, window, requested int, err error) (int, error) {
	if n < 0 || n > window {
		return 0, fmt.Errorf("invalid read count %d for %d-byte buffer", n, window)
	}
	if n < window && err == nil {
		return n, io.ErrUnexpectedEOF
	}
	if err != nil && !(n == window && err == io.EOF) {
		return n, err
	}
	if n < requested {
		return n, io.EOF
	}
	return n, nil
}
