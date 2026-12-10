package storage

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	ioctlDiskGeometryEx    = 0x000700A0
	ioctlDiskLength        = 0x0007405C
	ioctlStorageNumber     = 0x002D1080
	ioctlStorageProperty   = 0x002D1400
	storageDeviceProperty  = 0
	storageAlignment       = 6
	deviceDescriptorHeader = 36
)

func diskPath(number uint32) string {
	return fmt.Sprintf(`\\.\PhysicalDrive%d`, number)
}

func openDevice(path string, readData bool) (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return windows.InvalidHandle, err
	}
	var access uint32
	if readData {
		access = windows.GENERIC_READ
	}
	h, err := windows.CreateFile(name, access, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		nil, windows.OPEN_EXISTING, 0, 0)
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return h, fmt.Errorf("open %q: access denied (Windows may require an Administrator terminal): %w", path, err)
	}
	if err != nil {
		return h, fmt.Errorf("open %q: %w", path, err)
	}
	return h, nil
}

func diskInterfaces(ctx context.Context) ([]uint16, error) {
	guid := windows.GUID{Data1: 0x53f56307, Data2: 0xb6bf, Data3: 0x11d0,
		Data4: [8]byte{0x94, 0xf2, 0, 0xa0, 0xc9, 0x1e, 0xfb, 0x8b}}
	cfgMgr := windows.NewLazySystemDLL("CfgMgr32.dll")
	listSize := cfgMgr.NewProc("CM_Get_Device_Interface_List_SizeW")
	list := cfgMgr.NewProc("CM_Get_Device_Interface_ListW")
	for _, proc := range []*windows.LazyProc{listSize, list} {
		if err := proc.Find(); err != nil {
			return nil, err
		}
	}

	// A device arriving between these two calls can invalidate the size.
	const flags = windows.CM_GET_DEVICE_INTERFACE_LIST_PRESENT
	for range 3 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var size uint32
		ret, _, _ := syscall.SyscallN(listSize.Addr(), uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&guid)), 0, flags)
		if result := windows.CONFIGRET(ret); result != windows.CR_SUCCESS {
			return nil, fmt.Errorf("get disk interface list size: %w", result)
		}
		if size == 0 || size > 1<<20 {
			return nil, fmt.Errorf("invalid disk interface list size %d UTF-16 units", size)
		}
		buf := make([]uint16, size)
		ret, _, _ = syscall.SyscallN(list.Addr(), uintptr(unsafe.Pointer(&guid)), 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(size), flags)
		switch result := windows.CONFIGRET(ret); result {
		case windows.CR_SUCCESS:
			return buf, nil
		case windows.CR_BUFFER_SMALL:
			continue
		default:
			return nil, fmt.Errorf("get disk interface list: %w", result)
		}
	}
	return nil, errors.New("disk interface list changed repeatedly during enumeration")
}

// Disks returns the discovered disks and diagnostics for interfaces that failed.
func Disks(ctx context.Context) ([]DiskInfo, []error, error) {
	interfaces, err := diskInterfaces(ctx)
	if err != nil {
		return nil, nil, err
	}
	disks := make([]DiskInfo, 0)
	var diagnostics []error
	seen := make(map[uint32]bool)
	for len(interfaces) > 0 {
		if err := ctx.Err(); err != nil {
			return disks, diagnostics, err
		}
		end := slices.Index(interfaces, 0)
		if end == 0 {
			slices.SortFunc(disks, func(a, b DiskInfo) int {
				return cmp.Compare(a.Number, b.Number)
			})
			return disks, diagnostics, nil
		}
		if end < 0 {
			break
		}
		path := windows.UTF16ToString(interfaces[:end])
		interfaces = interfaces[end+1:]
		info, err := describeDevice(path)
		if err != nil {
			diagnostics = append(diagnostics, err)
			continue
		}
		if !seen[info.Number] {
			disks = append(disks, info)
			seen[info.Number] = true
		}
	}
	return nil, nil, errors.New("unterminated Windows disk interface list")
}

func fileDeviceNumber(h windows.Handle) (uint32, error) {
	const fileDeviceDisk = 7
	// STORAGE_DEVICE_NUMBER contains three DWORDs.
	var buf [12]byte
	data, err := deviceControl(h, ioctlStorageNumber, nil, buf[:])
	if err != nil {
		return 0, fmt.Errorf("query device number: %w", err)
	}
	if len(data) < len(buf) || binary.LittleEndian.Uint32(data) != fileDeviceDisk {
		return 0, errors.New("missing or invalid disk device number descriptor")
	}
	number := binary.LittleEndian.Uint32(data[4:8])
	if number == math.MaxUint32 {
		return 0, errors.New("Windows did not assign a physical disk number")
	}
	return number, nil
}

func DescribeDisk(number uint32) (DiskInfo, error) {
	info, err := describeDevice(diskPath(number))
	if err == nil && info.Number != number {
		return DiskInfo{}, fmt.Errorf("requested disk %d, Windows reported disk %d", number, info.Number)
	}
	return info, err
}

func describeDevice(path string) (DiskInfo, error) {
	// These metadata queries can use a handle without data access.
	h, err := openDevice(path, false)
	if err != nil {
		return DiskInfo{}, err
	}
	defer windows.CloseHandle(h)
	number, err := fileDeviceNumber(h)
	if err != nil {
		return DiskInfo{}, fmt.Errorf("%q: %w", path, err)
	}
	info := diskGeometry(h, false)
	info.Number = number
	deviceProperties(h, &info)
	return info, nil
}

func diskGeometry(h windows.Handle, queryLength bool) DiskInfo {
	var info DiskInfo
	var buf [4096]byte
	// DISK_GEOMETRY_EX begins with a 24-byte DISK_GEOMETRY and an int64 disk size.
	if data, err := deviceControl(h, ioctlDiskGeometryEx, nil, buf[:]); err == nil && len(data) >= 32 {
		sector := int64(binary.LittleEndian.Uint32(data[20:24]))
		if ValidSectorSize(sector) {
			info.LogicalSectorSize = &sector
		}
		info.SizeBytes = positiveLength(data[24:32])
	}
	if queryLength {
		if data, err := deviceControl(h, ioctlDiskLength, nil, buf[:8]); err == nil && len(data) == 8 {
			info.SizeBytes = positiveLength(data)
		}
	}
	// STORAGE_ACCESS_ALIGNMENT_DESCRIPTOR stores the sector sizes at byte 16.
	if data := property(h, storageAlignment, buf[:28], 28); data != nil {
		logical := int64(binary.LittleEndian.Uint32(data[16:20]))
		physical := int64(binary.LittleEndian.Uint32(data[20:24]))
		if ValidSectorSize(logical) {
			info.LogicalSectorSize = &logical
		}
		if ValidSectorSize(physical) && (info.LogicalSectorSize == nil || physical >= *info.LogicalSectorSize) {
			info.PhysicalSectorSize = &physical
		}
	}
	return info
}

func positiveLength(data []byte) *int64 {
	length := int64(binary.LittleEndian.Uint64(data))
	if length <= 0 {
		return nil
	}
	return &length
}

func deviceProperties(h windows.Handle, info *DiskInfo) {
	var buf [4096]byte
	data := property(h, storageDeviceProperty, buf[:], deviceDescriptorHeader)
	if data == nil {
		return
	}
	vendor := descriptorString(data, binary.LittleEndian.Uint32(data[12:16]))
	product := descriptorString(data, binary.LittleEndian.Uint32(data[16:20]))
	info.Model = knownString(strings.TrimSpace(vendor + " " + product))
	info.Serial = knownString(descriptorString(data, binary.LittleEndian.Uint32(data[24:28])))
	bus := binary.LittleEndian.Uint32(data[28:32])
	names := [...]string{"", "SCSI", "ATAPI", "ATA", "IEEE 1394", "SSA", "Fibre Channel", "USB",
		"RAID", "iSCSI", "SAS", "SATA", "SD", "MMC", "Virtual", "File-backed virtual",
		"Storage Spaces", "NVMe", "SCM", "UFS", "NVMe-oF"}
	if bus < uint32(len(names)) {
		info.BusType = knownString(names[bus])
	}
}

func knownString(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func descriptorString(data []byte, offset uint32) string {
	if offset < deviceDescriptorHeader || uint64(offset) >= uint64(len(data)) {
		return ""
	}
	value, _, ok := bytes.Cut(data[offset:], []byte{0})
	if !ok {
		return ""
	}
	for _, b := range value {
		if b < ' ' || b > '~' {
			return ""
		}
	}
	return strings.TrimSpace(string(value))
}

func property(h windows.Handle, id uint32, out []byte, minimum int) []byte {
	// STORAGE_PROPERTY_QUERY with PropertyStandardQuery and no parameters.
	var query [12]byte
	binary.LittleEndian.PutUint32(query[:4], id)
	data, err := deviceControl(h, ioctlStorageProperty, query[:], out)
	if err != nil || len(data) < minimum {
		return nil
	}
	size := binary.LittleEndian.Uint32(data[4:8])
	version := binary.LittleEndian.Uint32(data[:4])
	if version < uint32(minimum) || version > size || size > uint32(len(data)) {
		return nil
	}
	return data[:size]
}

func deviceControl(h windows.Handle, code uint32, input, output []byte) ([]byte, error) {
	var in *byte
	if len(input) > 0 {
		in = &input[0]
	}
	var n uint32
	err := windows.DeviceIoControl(h, code, in, uint32(len(input)), &output[0], uint32(len(output)), &n, nil)
	if err != nil {
		return nil, err
	}
	if n > uint32(len(output)) {
		return nil, fmt.Errorf("Windows returned %d bytes for a %d-byte buffer", n, len(output))
	}
	return output[:n], nil
}

type rawDisk struct {
	mu           sync.Mutex
	handle       windows.Handle
	size, sector int64
}

func OpenDisk(number uint32) (Reader, error) {
	path := diskPath(number)
	h, err := openDevice(path, true)
	if err != nil {
		return nil, err
	}
	info := diskGeometry(h, true)
	if info.SizeBytes == nil || info.LogicalSectorSize == nil || *info.SizeBytes%*info.LogicalSectorSize != 0 {
		_ = windows.CloseHandle(h)
		return nil, fmt.Errorf("%q: disk length or logical sector size unavailable or inconsistent", path)
	}
	return &rawDisk{handle: h, size: *info.SizeBytes, sector: *info.LogicalSectorSize}, nil
}

func (d *rawDisk) Size() int64       { return d.size }
func (d *rawDisk) SectorSize() int64 { return d.sector }

func (d *rawDisk) Identity() (DiskInfo, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.handle == windows.InvalidHandle {
		return DiskInfo{}, errors.New("raw disk is closed")
	}
	number, err := fileDeviceNumber(d.handle)
	if err != nil {
		return DiskInfo{}, err
	}
	info := DiskInfo{Number: number}
	deviceProperties(d.handle, &info)
	return info, nil
}

func (d *rawDisk) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.handle == windows.InvalidHandle {
		return nil
	}
	h := d.handle
	d.handle = windows.InvalidHandle
	return windows.CloseHandle(h)
}

func (d *rawDisk) ReadAt(p []byte, off int64) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.handle == windows.InvalidHandle {
		return 0, errors.New("raw disk is closed")
	}
	return readAligned(rawHandle(d.handle), p, off, d.size, d.sector)
}

type rawHandle windows.Handle

func (h rawHandle) ReadAt(p []byte, off int64) (int, error) {
	handle := windows.Handle(h)
	position, err := windows.Seek(handle, off, io.SeekStart)
	if err != nil {
		return 0, err
	}
	if position != off {
		return 0, fmt.Errorf("requested disk offset %d, Windows returned %d", off, position)
	}
	var read uint32
	err = windows.ReadFile(handle, p, &read, nil)
	return int(read), err
}
