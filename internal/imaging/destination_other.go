//go:build !windows

package imaging

import "disk-recovery/internal/storage"

func OpenDestination(storage.PhysicalReader, uint32, string) (File, File, error) {
	return nil, nil, storage.ErrUnsupportedPlatform
}
