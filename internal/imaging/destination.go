package imaging

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"disk-recovery/internal/storage"
)

const mapSuffix = ".map.jsonl"
const mapHeadroom = 64 << 10

// MapPath returns the sidecar path for an output image.
func MapPath(path string) string { return path + mapSuffix }

type File interface {
	Output
	io.Closer
}

// RecoveryDirectory is a newly created directory held open for the operation.
type RecoveryDirectory interface {
	Child(string, func(RecoveryDirectory) error) error
	WriteFile(string, func(io.Writer) error, func(io.Writer, string, error) error) error
	WriteSummary(func(io.Writer) error) error
}

var ErrDestinationPath = errors.New("invalid destination path")

// splitDestination accepts absolute drive-letter paths, with no components
// whose Windows interpretation can differ from the literal name.
func splitDestination(path string) (string, []string, error) {
	root, parts, err := splitOutputPath(path)
	if err != nil {
		return "", nil, err
	}
	if !validComponent(parts[len(parts)-1] + mapSuffix) {
		return "", nil, fmt.Errorf("%w: sidecar file name is too long", ErrDestinationPath)
	}
	return root, parts, nil
}

func splitOutputPath(path string) (string, []string, error) {
	path = strings.ReplaceAll(path, "/", "\\")
	if !utf8.ValidString(path) || len(path) < 4 || len(path) > 32000 ||
		!(path[0] >= 'A' && path[0] <= 'Z' || path[0] >= 'a' && path[0] <= 'z') || path[1:3] != `:\` {
		return "", nil, fmt.Errorf("%w: supply an absolute drive-letter file path", ErrDestinationPath)
	}
	parts := strings.Split(path[3:], "\\")
	if len(parts) > 128 {
		return "", nil, fmt.Errorf("%w: too many path components", ErrDestinationPath)
	}
	for _, name := range parts {
		if !validComponent(name) {
			return "", nil, fmt.Errorf("%w: unsafe component %q", ErrDestinationPath, name)
		}
	}
	return path[:3], parts, nil
}

func validComponent(name string) bool {
	if name == "" || len(utf16.Encode([]rune(name))) > 255 || strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
		return false
	}
	for _, c := range name {
		if c < 32 || strings.ContainsRune(`<>:"/\|?*`, c) {
			return false
		}
	}
	base, _, _ := strings.Cut(name, ".")
	base = strings.ToUpper(strings.TrimRight(base, " "))
	switch base {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return false
	}
	for _, prefix := range []string{"COM", "LPT"} {
		if digit, ok := strings.CutPrefix(base, prefix); ok && digit != "" &&
			utf8.RuneCountInString(digit) == 1 && strings.Contains("123456789¹²³", digit) {
			return false
		}
	}
	return true
}

func directDisk(info storage.DiskInfo) bool {
	if info.BusType == nil {
		return false
	}
	switch *info.BusType {
	case "ATA", "SATA", "SAS", "USB", "NVMe", "IEEE 1394", "SD", "MMC", "UFS":
		return true
	default:
		return false
	}
}

func validateDestination(source storage.DiskInfo, disks []uint32, available uint64, size int64, describe func(uint32) (storage.DiskInfo, error)) error {
	if err := validateDiskSeparation(source, disks, describe); err != nil {
		return err
	}
	if size <= 0 || available < uint64(size)+mapHeadroom {
		return fmt.Errorf("destination has %d bytes available; imaging requires %d bytes plus %d bytes of map headroom",
			available, size, mapHeadroom)
	}
	return nil
}

func validateDiskSeparation(source storage.DiskInfo, disks []uint32, describe func(uint32) (storage.DiskInfo, error)) error {
	if !directDisk(source) {
		return errors.New("source disk transport cannot be verified as a direct disk")
	}
	if len(disks) == 0 {
		return errors.New("destination volume has no verified disk extents")
	}
	for _, disk := range disks {
		if disk == source.Number {
			return fmt.Errorf("destination volume spans source disk %d", disk)
		}
		info, err := describe(disk)
		if err != nil {
			return fmt.Errorf("resolve destination disk %d: %w", disk, err)
		}
		if info.Number != disk || !directDisk(info) {
			return fmt.Errorf("destination disk %d has unverified backing storage", disk)
		}
	}
	return nil
}
