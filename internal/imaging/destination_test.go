package imaging

import (
	"errors"
	"math"
	"slices"
	"strings"
	"testing"

	"disk-recovery/internal/storage"
)

func TestSplitDestination(t *testing.T) {
	root, parts, err := splitDestination("E:/my images/usb.img")
	if err != nil || root != `E:\` || !slices.Equal(parts, []string{"my images", "usb.img"}) {
		t.Fatalf("split = %q, %q, %v", root, parts, err)
	}
	for _, path := range []string{
		"relative.img", `C:relative.img`, `\\server\share\usb.img`, `\\?\C:\usb.img`, `C:\`,
		`C:\..\usb.img`, `C:\.\usb.img`, `C:\\usb.img`, `C:\usb.img:stream`,
		`C:\NUL.img`, `C:\LPT³.img`, `C:\CON .img`, `C:\usb.img.`, "C:\\usb.img ",
		"C:\\bad\x00.img", "C:\\" + strings.Repeat("a", 251),
	} {
		if _, _, err := splitDestination(path); !errors.Is(err, ErrDestinationPath) {
			t.Errorf("splitDestination(%q) = %v", path, err)
		}
	}
}

func TestValidateDestination(t *testing.T) {
	usb, nvme, virtual := "USB", "NVMe", "File-backed virtual"
	source := storage.DiskInfo{Number: 1, BusType: &usb}
	safe := storage.DiskInfo{Number: 2, BusType: &nvme}
	probeErr := errors.New("no access to extent disk")
	for _, tc := range []struct {
		name   string
		source storage.DiskInfo
		disks  []uint32
		free   uint64
		size   int64
		want   string
	}{
		{"safe", source, []uint32{2}, 1024 + mapHeadroom, 1024, ""},
		{"source extent anywhere", source, []uint32{2, 1}, 1024 + mapHeadroom, 1024, "source disk"},
		{"no extents", source, nil, 1024 + mapHeadroom, 1024, "no verified"},
		{"unresolved extent", source, []uint32{3}, 1024 + mapHeadroom, 1024, "no access"},
		{"virtual destination", source, []uint32{4}, 1024 + mapHeadroom, 1024, "unverified backing"},
		{"number mismatch", source, []uint32{5}, 1024 + mapHeadroom, 1024, "unverified backing"},
		{"unverified source", storage.DiskInfo{Number: 1}, []uint32{2}, 1024 + mapHeadroom, 1024, "source disk transport"},
		{"insufficient capacity", source, []uint32{2}, 1023 + mapHeadroom, 1024, "bytes available"},
		{"small available / huge size", source, []uint32{2}, 1024, math.MaxInt64, "bytes available"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateDestination(tc.source, tc.disks, tc.free, tc.size, func(n uint32) (storage.DiskInfo, error) {
				switch n {
				case 2, 5:
					return safe, nil
				case 4:
					return storage.DiskInfo{Number: n, BusType: &virtual}, nil
				default:
					return storage.DiskInfo{}, probeErr
				}
			})
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("validate = %v, want %q", err, tc.want)
			}
		})
	}
}
