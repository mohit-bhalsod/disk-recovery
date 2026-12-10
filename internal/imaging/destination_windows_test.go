package imaging

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"disk-recovery/internal/storage"

	"golang.org/x/sys/windows"
)

func TestWriteReportAtExclusiveAndRollback(t *testing.T) {
	dir := t.TempDir()
	parent, err := openDirectory(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(parent)
	const name = "listing.csv"
	path := filepath.Join(dir, name)
	fail := errors.New("injected report failure")
	if err := writeReportAt(parent, name, path, func(w io.Writer) error {
		_, _ = io.WriteString(w, "incomplete")
		return fail
	}); !errors.Is(err, fail) {
		t.Fatalf("failed write = %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("incomplete report left behind: %v", err)
	}
	write := func(w io.Writer) error {
		_, err := io.WriteString(w, "complete")
		return err
	}
	if err := writeReportAt(parent, name, path, write); err != nil {
		t.Fatal(err)
	}
	if err := writeReportAt(parent, name, path, func(io.Writer) error {
		t.Error("opened existing report for writing")
		return nil
	}); err == nil {
		t.Fatal("existing report was accepted")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "complete" {
		t.Fatalf("report contents %q, error %v", data, err)
	}
}

func TestWindowsExtentResponses(t *testing.T) {
	le := binary.LittleEndian
	data := make([]byte, 56)
	le.PutUint32(data, 2)
	le.PutUint32(data[8:], 12)
	le.PutUint64(data[16:], 4096)
	le.PutUint64(data[24:], 8192)
	le.PutUint32(data[32:], 2)
	le.PutUint64(data[48:], 512)
	disks, err := parseExtents(data)
	if err != nil || !slices.Equal(disks, []uint32{12, 2}) {
		t.Fatalf("parseExtents = %v, %v", disks, err)
	}
	for _, truncated := range []int{0, 4, 8, 31, 55} {
		if _, err := parseExtents(data[:truncated]); err == nil {
			t.Errorf("accepted response truncated to %d", truncated)
		}
	}
	le.PutUint64(data[48:], 1<<63)
	if _, err := parseExtents(data); err == nil {
		t.Error("accepted overflowing extent")
	}
	le.PutUint32(data, 65)
	if _, err := parseExtents(data); err == nil {
		t.Error("accepted extent count beyond limit")
	}
}

func TestWindowsExclusiveOutputCreation(t *testing.T) {
	path := t.TempDir()
	root, err := openDirectory(path)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(root)
	childPath := filepath.Join(path, "fixtures")
	if err := os.Mkdir(childPath, 0700); err != nil {
		t.Fatal(err)
	}
	child, err := openChildDirectory(root, "fixtures")
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(child)
	name := "synthetic.img"
	target := filepath.Join(childPath, name)
	img, mapping, err := createOutputs(child, name, target)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := img.Write([]byte("fixture")); err != nil {
		t.Error(err)
	}
	if _, err := mapping.Write([]byte("manifest")); err != nil {
		t.Error(err)
	}
	if err := errors.Join(img.Sync(), mapping.Sync(), img.Close(), mapping.Close()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := createOutputs(child, name, target); err == nil {
		t.Fatal("overwrote existing sidecar")
	}
	if original, err := os.ReadFile(target + mapSuffix); err != nil || string(original) != "manifest" {
		t.Fatalf("existing sidecar = %q, %v", original, err)
	}
	if err := os.Remove(target + mapSuffix); err != nil {
		t.Fatal(err)
	}
	if _, _, err := createOutputs(child, name, target); err == nil {
		t.Fatal("overwrote existing image")
	}
	if original, err := os.ReadFile(target); err != nil || string(original) != "fixture" {
		t.Fatalf("existing image = %q, %v", original, err)
	}
	if _, err := os.Stat(target + mapSuffix); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("sidecar reservation rollback: %v", err)
	}
	if _, err := openChildDirectory(child, name); err == nil {
		t.Fatal("opened regular file as destination parent")
	}
}

func TestWindowsDestinationDoesNotFollowJunction(t *testing.T) {
	dir := t.TempDir()
	target := t.TempDir()
	junction := filepath.Join(dir, "alias")
	if err := os.Mkdir(junction, 0700); err != nil {
		t.Fatal(err)
	}
	if err := makeFixtureJunction(junction, target); err != nil {
		t.Fatal(err)
	}
	root, err := openDirectory(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(root)
	if child, err := openChildDirectory(root, "alias"); err == nil {
		_ = windows.CloseHandle(child)
		t.Fatal("followed a directory junction")
	}
}

// A mount-point reparse buffer lets us exercise a real junction without
// requiring the Windows privilege for symbolic links.
func makeFixtureJunction(path, target string) error {
	substitute, err := windows.UTF16FromString(`\??\` + target)
	if err != nil {
		return err
	}
	display, err := windows.UTF16FromString(target)
	if err != nil {
		return err
	}
	names := append(substitute, display...)
	buf := make([]byte, 16+2*len(names))
	le := binary.LittleEndian
	le.PutUint32(buf, windows.IO_REPARSE_TAG_MOUNT_POINT)
	le.PutUint16(buf[4:], uint16(len(buf)-8))
	le.PutUint16(buf[10:], uint16(2*(len(substitute)-1)))
	le.PutUint16(buf[12:], uint16(2*len(substitute)))
	le.PutUint16(buf[14:], uint16(2*(len(display)-1)))
	for i, unit := range names {
		le.PutUint16(buf[16+2*i:], unit)
	}
	fileName, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(fileName, windows.FILE_WRITE_ATTRIBUTES, directoryShare, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	var n uint32
	return windows.DeviceIoControl(h, windows.FSCTL_SET_REPARSE_POINT, &buf[0], uint32(len(buf)), nil, 0, &n, nil)
}

type mockDisk struct {
	testImage
	info storage.DiskInfo
	err  error
}

func (d mockDisk) Identity() (storage.DiskInfo, error) { return d.info, d.err }

func TestWindowsImagingDestinationGatesWrites(t *testing.T) {
	for _, tc := range []struct {
		name    string
		want    string
		extents []uint32
		free    uint64
		number  uint32
	}{
		{"same disk", "spans source disk", []uint32{1}, 1024 + mapHeadroom, 1},
		{"wrong identity", "expected disk", []uint32{2}, 1024 + mapHeadroom, 0},
		{"too small", "bytes available", []uint32{2}, 512, 1},
		{"separate disk", "", []uint32{2}, 1024 + mapHeadroom, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			const name = "new.img"
			output := filepath.Join(root, name)
			bus := "USB"
			mock := mockDisk{
				testImage: testImage{size: 1024, read: bytes.NewReader(make([]byte, 1024)).ReadAt},
				info:      storage.DiskInfo{Number: 1, BusType: &bus},
			}
			img, mapping, err := openDestination(mock, tc.number, `E:\new.img`,
				func(string) (windows.Handle, error) { return openDirectory(root) },
				func(windows.Handle, int64) ([]uint32, uint64, error) { return tc.extents, tc.free, nil },
				func(n uint32) (storage.DiskInfo, error) { return storage.DiskInfo{Number: n, BusType: &bus}, nil })
			if tc.want != "" {
				if err == nil || !strings.Contains(err.Error(), tc.want) || img != nil || mapping != nil {
					t.Fatalf("gate result %v, %v, %v", img, mapping, err)
				}
				dir, err := os.ReadDir(root)
				if err != nil || len(dir) != 0 {
					t.Fatalf("outputs exist after rejection: %v, %v", dir, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := errors.Join(img.Close(), mapping.Close()); err != nil {
				t.Fatal(err)
			}
			for _, path := range []string{output, MapPath(output)} {
				if _, err := os.Stat(path); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
