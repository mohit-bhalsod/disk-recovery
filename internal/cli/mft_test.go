package cli

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"disk-recovery/internal/filesystem/ntfs"
)

func TestMFTMetadataReportsUnresolvedAttributeList(t *testing.T) {
	report := describeMFTRecord(1, 8, ntfs.Record{
		Base: (9 << 48) | 4,
		Attributes: []ntfs.Attribute{
			{Type: 0x20, Resident: true, Value: []byte("attributes")},
			{Type: 0x30, Resident: true, Value: []byte("malformed name")},
		},
	}, false)
	if len(report.Diagnostics) != 2 || !strings.Contains(report.Diagnostics[0], "attribute list") ||
		!strings.Contains(report.Diagnostics[1], "invalid FILE_NAME") || len(report.Names) != 0 {
		t.Fatalf("unexpected incomplete report: %+v", report)
	}
	if report.BaseRecord == nil || *report.BaseRecord != 4 || report.BaseSequence == nil || *report.BaseSequence != 9 {
		t.Fatalf("base reference was not unpacked: %+v", report)
	}
}

func TestMFTCommand(t *testing.T) {
	for _, tc := range []struct {
		name       string
		record     string
		corruption int
		exit       int
		diagnostic string
	}{
		{"selected record", "5", 0, exitSuccess, ""},
		{"explicit record zero", "0", 0, exitSuccess, ""},
		{"missing record", "", 0, exitUsage, "--record N is required"},
		{"past initialized MFT", "8", 0, exitFailure, "outside initialized data"},
		{"torn record", "5", 14*512 + 510, exitFailure, "update sequence mismatch"},
		{"mirror used", "5", 4 * 512, exitPartial, "bootstrap used the mirror"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			img := mftCommandImage()
			if tc.corruption != 0 {
				img[tc.corruption] ^= 1
			}
			path := filepath.Join(t.TempDir(), "mft.img")
			if err := os.WriteFile(path, img, 0600); err != nil {
				t.Fatal(err)
			}
			args := []string{"mft", "--image", path}
			if tc.record != "" {
				args = append(args, "--record", tc.record)
			}
			var stdout, stderr bytes.Buffer
			// Attach through the same root constructor used by the executable.
			code := Run(t.Context(), args, &stdout, &stderr)
			if code != tc.exit || !strings.Contains(stderr.String(), tc.diagnostic) {
				t.Fatalf("exit = %d, stderr = %q, stdout = %q", code, stderr.String(), stdout.String())
			}
			if code != exitSuccess && code != exitPartial {
				if stdout.Len() != 0 {
					t.Fatalf("unexpected stdout: %s", stdout.String())
				}
				return
			}
			var report mftReport
			if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
				t.Fatal(err)
			}
			if report.Partition != 1 || strconv.FormatUint(report.Record, 10) != tc.record ||
				report.Sequence != 9 || !report.InUse || report.UsedMirror != (code == exitPartial) {
				t.Fatalf("unexpected report: %+v", report)
			}
			if report.Record == 0 {
				if len(report.Attributes) != 1 || report.Attributes[0].Resident ||
					report.Attributes[0].FirstVCN == nil || *report.Attributes[0].FirstVCN != 0 {
					t.Fatalf("unexpected MFT data attribute: %+v", report.Attributes)
				}
				return
			}
			if len(report.Names) != 1 || report.Names[0] != (mftName{"sample.txt", 1, 5, 7}) ||
				len(report.Attributes) != 2 || !report.Attributes[1].Resident || report.Attributes[1].LogicalBytes != 5 {
				t.Fatalf("unexpected file metadata: %+v", report)
			}
			if strings.Contains(stdout.String(), "hello") {
				t.Fatal("resident file contents leaked into metadata")
			}
		})
	}
}

func mftCommandImage() []byte {
	le := binary.LittleEndian
	img := make([]byte, 128*512)
	copy(img[3:], "NTFS    ")
	le.PutUint16(img[11:], 512)
	img[13], img[64] = 1, 246
	le.PutUint64(img[40:], 128)
	le.PutUint64(img[48:], 4)
	le.PutUint64(img[56:], 80)
	img[510], img[511] = 0x55, 0xaa
	writeRecord := func(lba int, attrs ...[]byte) {
		record := img[lba*512 : (lba+2)*512]
		copy(record, "FILE")
		le.PutUint16(record[4:], 48)
		le.PutUint16(record[6:], 3)
		le.PutUint16(record[16:], 9)
		le.PutUint16(record[20:], 56)
		le.PutUint16(record[22:], 1)
		le.PutUint32(record[28:], 1024)
		at := 56
		for _, attr := range attrs {
			copy(record[at:], attr)
			at += len(attr)
		}
		le.PutUint32(record[at:], 0xffffffff)
		le.PutUint32(record[24:], uint32(at+4))
		for _, pos := range []int{48, 510, 1022} {
			le.PutUint16(record[pos:], 123)
		}
	}
	resident := func(kind uint32, value []byte) []byte {
		attr := make([]byte, (24+len(value)+7)&^7)
		le.PutUint32(attr, kind)
		le.PutUint32(attr[4:], uint32(len(attr)))
		le.PutUint32(attr[16:], uint32(len(value)))
		le.PutUint16(attr[20:], 24)
		copy(attr[24:], value)
		return attr
	}
	data := make([]byte, 72)
	le.PutUint32(data, 0x80)
	le.PutUint32(data[4:], uint32(len(data)))
	data[8] = 1
	le.PutUint64(data[24:], 15)
	le.PutUint16(data[32:], 64)
	for _, at := range []int{40, 48, 56} {
		le.PutUint64(data[at:], 16*512)
	}
	copy(data[64:], []byte{0x11, 16, 4, 0})
	writeRecord(4, data)
	writeRecord(80, data)
	const name = "sample.txt"
	value := make([]byte, 66+2*len(name))
	le.PutUint64(value, 5|7<<48)
	value[64], value[65] = byte(len(name)), 1
	for i := range len(name) {
		value[66+2*i] = name[i]
	}
	writeRecord(14, resident(0x30, value), resident(0x80, []byte("hello")))
	return img
}
