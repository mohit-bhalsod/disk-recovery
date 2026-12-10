//go:build !windows

package imaging

import (
	"io"

	"disk-recovery/internal/storage"
)

func WriteReport(storage.Reader, string, func(io.Writer) error) error {
	return storage.ErrUnsupportedPlatform
}

func WriteRecovery(storage.Reader, string, func(io.Writer) error, func(io.Writer, string, error) error) error {
	return storage.ErrUnsupportedPlatform
}

func WithRecoveryDirectory(storage.Reader, string, func(RecoveryDirectory) error) error {
	return storage.ErrUnsupportedPlatform
}

func OpenDestination(storage.PhysicalReader, uint32, string) (File, File, error) {
	return nil, nil, storage.ErrUnsupportedPlatform
}
