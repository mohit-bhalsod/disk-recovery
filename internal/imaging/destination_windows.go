package imaging

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strings"
	"unsafe"

	"disk-recovery/internal/storage"

	"golang.org/x/sys/windows"
)

const directoryAccess = windows.FILE_READ_ATTRIBUTES | windows.FILE_TRAVERSE | windows.SYNCHRONIZE
const directoryShare = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE

func OpenDestination(src storage.PhysicalReader, requested uint32, path string) (File, File, error) {
	return openDestination(src, requested, path, openDirectory, probeVolume, storage.DescribeDisk)
}

func openDestination(
	src storage.PhysicalReader, requested uint32, path string,
	openRoot func(string) (windows.Handle, error),
	probe func(windows.Handle, int64) ([]uint32, uint64, error),
	describe func(uint32) (storage.DiskInfo, error),
) (File, File, error) {
	rootPath, parts, err := splitDestination(path)
	if err != nil {
		return nil, nil, err
	}
	root, err := openRoot(rootPath)
	if err != nil {
		return nil, nil, err
	}
	defer windows.CloseHandle(root)
	disks, available, err := probe(root, src.Size())
	if err != nil {
		return nil, nil, err
	}
	identity, err := src.Identity()
	if err != nil {
		return nil, nil, fmt.Errorf("resolve source disk: %w", err)
	}
	if identity.Number != requested {
		return nil, nil, fmt.Errorf("source handle reports disk %d; expected disk %d", identity.Number, requested)
	}
	if err := validateDestination(identity, disks, available, src.Size(), describe); err != nil {
		return nil, nil, err
	}
	parent, closeParents, err := openOutputParent(root, parts[:len(parts)-1])
	if err != nil {
		return nil, nil, err
	}
	defer closeParents()
	return createOutputs(parent, parts[len(parts)-1], path)
}

// Directory handles deny delete sharing and stay open until the output is
// created relative to its verified parent.
func openOutputParent(root windows.Handle, parts []string) (windows.Handle, func(), error) {
	parent := root
	var children []windows.Handle
	closeChildren := func() {
		for i := len(children) - 1; i >= 0; i-- {
			_ = windows.CloseHandle(children[i])
		}
	}
	for _, part := range parts {
		child, err := openChildDirectory(parent, part)
		if err != nil {
			closeChildren()
			return windows.InvalidHandle, nil, err
		}
		children = append(children, child)
		parent = child
	}
	return parent, closeChildren, nil
}

// WriteReport creates a new report without following destination reparse points.
// For a physical source, every destination disk must be verified as separate.
func WriteReport(source storage.Reader, path string, write func(io.Writer) error) error {
	return withOutputParent(source, path, func(parent windows.Handle, name string) error {
		return writeReportAt(parent, name, path, write)
	})
}

func withOutputParent(source storage.Reader, path string, use func(windows.Handle, string) error) error {
	rootPath, parts, err := splitOutputPath(path)
	if err != nil {
		return err
	}
	root, err := openDirectory(rootPath)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(root)
	guid, err := volumeRoot(root)
	if err != nil {
		return err
	}
	if disk, ok := source.(storage.PhysicalReader); ok {
		identity, err := disk.Identity()
		if err != nil {
			return fmt.Errorf("resolve source disk: %w", err)
		}
		disks, _, err := volumeCapacity(guid)
		if err != nil {
			return err
		}
		if err := validateDiskSeparation(identity, disks, storage.DescribeDisk); err != nil {
			return err
		}
	}
	parent, closeParents, err := openOutputParent(root, parts[:len(parts)-1])
	if err != nil {
		return err
	}
	defer closeParents()
	return use(parent, parts[len(parts)-1])
}

func writeReportAt(parent windows.Handle, name, path string, write func(io.Writer) error) error {
	h, err := openRelative(parent, name, windows.FILE_GENERIC_WRITE|windows.DELETE, 0, windows.FILE_CREATE,
		windows.FILE_NON_DIRECTORY_FILE|windows.FILE_SEQUENTIAL_ONLY)
	if err != nil {
		return fmt.Errorf("create new report %q: %w", path, err)
	}
	file := os.NewFile(uintptr(h), path)
	err = write(file)
	if err == nil {
		err = file.Sync()
	}
	if err != nil {
		remove := byte(1)
		if cleanup := windows.SetFileInformationByHandle(h, windows.FileDispositionInfo, &remove, 1); cleanup != nil {
			err = errors.Join(err, fmt.Errorf("remove incomplete report: %w", cleanup))
		}
	}
	if err = errors.Join(err, file.Close()); err != nil {
		return fmt.Errorf("write report %q: %w", path, err)
	}
	return nil
}

func probeVolume(root windows.Handle, imageSize int64) ([]uint32, uint64, error) {
	guidPath, err := volumeRoot(root)
	if err != nil {
		return nil, 0, err
	}
	var fileSystem [32]uint16
	if err := windows.GetVolumeInformationByHandle(root, nil, 0, nil, nil, nil, &fileSystem[0], uint32(len(fileSystem))); err != nil {
		return nil, 0, fmt.Errorf("query destination filesystem: %w", err)
	}
	if fs := windows.UTF16ToString(fileSystem[:]); imageSize > math.MaxUint32 &&
		(strings.EqualFold(fs, "FAT32") || strings.EqualFold(fs, "FAT")) {
		return nil, 0, fmt.Errorf("image size %d exceeds the destination %s file size limit", imageSize, fs)
	}
	return volumeCapacity(guidPath)
}

func openDirectory(path string) (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return windows.InvalidHandle, err
	}
	h, err := windows.CreateFile(name, directoryAccess, directoryShare, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return h, fmt.Errorf("open destination directory %q: %w", path, err)
	}
	return checkDirectory(h, path)
}

func openChildDirectory(parent windows.Handle, name string) (windows.Handle, error) {
	h, err := openRelative(parent, name, directoryAccess, directoryShare, windows.FILE_OPEN, windows.FILE_DIRECTORY_FILE)
	if err != nil {
		return h, fmt.Errorf("open destination directory %q: %w", name, err)
	}
	return checkDirectory(h, name)
}

func checkDirectory(h windows.Handle, name string) (windows.Handle, error) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		_ = windows.CloseHandle(h)
		return windows.InvalidHandle, fmt.Errorf("query directory %q: %w", name, err)
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 ||
		info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		_ = windows.CloseHandle(h)
		return windows.InvalidHandle, fmt.Errorf("destination component %q is not a plain directory", name)
	}
	return h, nil
}

func volumeRoot(root windows.Handle) (string, error) {
	const volumeNameGUID = 1
	var path [64]uint16
	n, err := windows.GetFinalPathNameByHandle(root, &path[0], uint32(len(path)), volumeNameGUID)
	if err != nil {
		return "", fmt.Errorf("resolve destination volume GUID: %w", err)
	}
	if n >= uint32(len(path)) {
		return "", errors.New("destination drive letter does not identify a local volume root")
	}
	value := windows.UTF16ToString(path[:n])
	guid, ok := strings.CutPrefix(value, `\\?\Volume`)
	if !ok || !strings.HasSuffix(guid, `\`) {
		return "", errors.New("destination drive letter does not identify a local volume root")
	}
	if _, err := windows.GUIDFromString(strings.TrimSuffix(guid, `\`)); err != nil {
		return "", errors.New("destination is not a volume root with a valid GUID")
	}
	return value, nil
}

func volumeCapacity(root string) ([]uint32, uint64, error) {
	const ioctlVolumeDiskExtents = 0x00560000
	name, err := windows.UTF16PtrFromString(strings.TrimSuffix(root, `\`))
	if err != nil {
		return nil, 0, err
	}
	h, err := windows.CreateFile(name, 0, directoryShare, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return nil, 0, fmt.Errorf("open destination volume for extent query: %w", err)
	}
	defer windows.CloseHandle(h)
	var buf [8 + 64*24]byte
	var n uint32
	if err := windows.DeviceIoControl(h, ioctlVolumeDiskExtents, nil, 0, &buf[0], uint32(len(buf)), &n, nil); err != nil {
		return nil, 0, fmt.Errorf("query destination volume disk extents: %w", err)
	}
	if n > uint32(len(buf)) {
		return nil, 0, errors.New("invalid destination extent response size")
	}
	disks, err := parseExtents(buf[:n])
	if err != nil {
		return nil, 0, err
	}
	rootName, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return nil, 0, err
	}
	var available uint64
	if err := windows.GetDiskFreeSpaceEx(rootName, &available, nil, nil); err != nil {
		return nil, 0, fmt.Errorf("query destination free space: %w", err)
	}
	return disks, available, nil
}

func parseExtents(data []byte) ([]uint32, error) {
	// VOLUME_DISK_EXTENTS has a DWORD count with padding, followed by
	// DISK_EXTENT records (DWORD disk number, padding, two LARGE_INTEGERs).
	if len(data) < 8 {
		return nil, errors.New("truncated destination extent response")
	}
	count := binary.LittleEndian.Uint32(data[:4])
	if count == 0 || count > 64 || int(count) > (len(data)-8)/24 {
		return nil, errors.New("invalid destination extent count")
	}
	disks := make([]uint32, 0, count)
	for i := range int(count) {
		entry := data[8+i*24 : 8+(i+1)*24]
		disk := binary.LittleEndian.Uint32(entry)
		start, length := binary.LittleEndian.Uint64(entry[8:]), binary.LittleEndian.Uint64(entry[16:])
		if disk == math.MaxUint32 || length == 0 || start > math.MaxInt64 || length > math.MaxInt64-start {
			return nil, errors.New("invalid destination disk extent")
		}
		disks = append(disks, disk)
	}
	return disks, nil
}

func createOutputs(parent windows.Handle, name, path string) (File, File, error) {
	const access = windows.FILE_GENERIC_WRITE
	const options = windows.FILE_NON_DIRECTORY_FILE | windows.FILE_SEQUENTIAL_ONLY
	mapName := MapPath(name)
	mapping, err := openRelative(parent, mapName, access|windows.DELETE, windows.FILE_SHARE_READ, windows.FILE_CREATE, options)
	if err != nil {
		return nil, nil, fmt.Errorf("create new sidecar %q: %w", mapName, err)
	}
	image, err := openRelative(parent, name, access, windows.FILE_SHARE_READ, windows.FILE_CREATE, options)
	if err != nil {
		deleteFile := byte(1)
		rollbackErr := windows.SetFileInformationByHandle(mapping, windows.FileDispositionInfo, &deleteFile, 1)
		closeErr := windows.CloseHandle(mapping)
		return nil, nil, errors.Join(fmt.Errorf("create new image %q: %w", name, err), rollbackErr, closeErr)
	}
	return os.NewFile(uintptr(image), path), os.NewFile(uintptr(mapping), MapPath(path)), nil
}

func openRelative(parent windows.Handle, name string, access, share, disposition, options uint32) (windows.Handle, error) {
	if !validComponent(name) {
		return windows.InvalidHandle, ErrDestinationPath
	}
	nativeName, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return windows.InvalidHandle, err
	}
	attr := windows.OBJECT_ATTRIBUTES{
		RootDirectory: parent, ObjectName: nativeName, Attributes: windows.OBJ_CASE_INSENSITIVE | windows.OBJ_DONT_REPARSE,
	}
	attr.Length = uint32(unsafe.Sizeof(attr))
	var h windows.Handle
	var status windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(&h, access, &attr, &status, nil, windows.FILE_ATTRIBUTE_NORMAL,
		share, disposition, options|windows.FILE_SYNCHRONOUS_IO_NONALERT|windows.FILE_OPEN_REPARSE_POINT, 0, 0)
	return h, err
}
