//go:build !windows

package imaging

import (
	"io"

	"disk-recovery/internal/storage"
)

func WriteReport(storage.Reader, string, func(io.Writer) error) error {
	return storage.ErrUnsupportedPlatform
}

func OpenDestination(storage.PhysicalReader, uint32, string) (File, File, error) {
	return nil, nil, storage.ErrUnsupportedPlatform
}
