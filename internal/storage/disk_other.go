//go:build !windows

package storage

import "context"

func Disks(context.Context) ([]DiskInfo, []error, error) {
	return nil, nil, ErrUnsupportedPlatform
}

func DescribeDisk(uint32) (DiskInfo, error) {
	return DiskInfo{}, ErrUnsupportedPlatform
}

func OpenDisk(uint32) (Reader, error) {
	return nil, ErrUnsupportedPlatform
}
