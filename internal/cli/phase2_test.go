package cli

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"disk-recovery/internal/imaging"
	"disk-recovery/internal/partition"
	"disk-recovery/internal/storage"
)

func TestPartitionsCommandOnSyntheticNTFS(t *testing.T) {
	path := filepath.Join(t.TempDir(), "prefixed.img")
	data := make([]byte, 2048)
	boot := data[512:]
	copy(boot[3:], "NTFS    ")
	binary.LittleEndian.PutUint16(boot[11:], 512)
	binary.LittleEndian.PutUint64(boot[40:], 3)
	boot[510], boot[511] = 0x55, 0xaa
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	args := []string{"partitions", "--image", path, "--offset", "512", "--json"}
	if code := Run(t.Context(), args, &stdout, &stderr); code != exitSuccess || stderr.Len() != 0 {
		t.Fatalf("status %d, stderr %q", code, stderr.String())
	}
	var got partition.Table
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Scheme != "ntfs" || len(got.Partitions) != 1 || got.Partitions[0].Offset != 512 || got.Partitions[0].Size != 1536 {
		t.Fatalf("unexpected result: %+v", got)
	}
	stdout.Reset()
	if code := Run(t.Context(), args[:len(args)-1], &stdout, &stderr); code != exitSuccess || !strings.Contains(stdout.String(), "size 1536 bytes") {
		t.Fatalf("status %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
	}
}

func TestPhase2UsageErrors(t *testing.T) {
	for _, args := range [][]string{
		{"partitions"},
		{"partitions", "--disk", "0", "--image", "test.img"},
		{"partitions", "--disk", "0", "--offset", "512"},
		{"partitions", "--image", "test.img", "--offset", "511"},
		{"partitions", "--image", "test.img", "--sector-size", "7"},
		{"image"},
		{"image", "--disk", "0"},
		{"image", "--output", "test.img"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := Run(t.Context(), args, &stdout, &stderr); code != exitUsage || stdout.Len() != 0 || stderr.Len() == 0 {
				t.Fatalf("status %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
			}
		})
	}
}

func TestInspectPartition(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ntfs-disk.img")
	data := make([]byte, 65*512)
	data[450], data[454], data[458], data[510], data[511] = 7, 1, 64, 0x55, 0xaa
	boot := data[512:]
	copy(boot[3:], "NTFS    ")
	binary.LittleEndian.PutUint16(boot[11:], 512)
	boot[13], boot[64] = 8, 246
	binary.LittleEndian.PutUint64(boot[40:], 64)
	binary.LittleEndian.PutUint64(boot[48:], 2)
	binary.LittleEndian.PutUint64(boot[56:], 4)
	boot[510], boot[511] = 0x55, 0xaa
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	args := []string{"inspect", "--image", path, "--partition", "1"}
	if code := Run(t.Context(), args, &stdout, &stderr); code != exitSuccess || stderr.Len() != 0 ||
		!strings.Contains(stdout.String(), `"offset_bytes":512`) || !strings.Contains(stdout.String(), `"mft_record_bytes":1024`) {
		t.Fatalf("status %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
	}
}

type fakePhysical struct {
	*bytes.Reader
	unreadable bool
	closed     bool
}

func (p *fakePhysical) SectorSize() int64                   { return 512 }
func (p *fakePhysical) Identity() (storage.DiskInfo, error) { return storage.DiskInfo{Number: 9}, nil }
func (p *fakePhysical) Close() error {
	p.closed = true
	return nil
}
func (p *fakePhysical) ReadAt(data []byte, off int64) (int, error) {
	if p.unreadable {
		return 0, io.ErrUnexpectedEOF
	}
	return p.Reader.ReadAt(data, off)
}

type fakeFile struct {
	bytes.Buffer
	closed bool
}

func (f *fakeFile) Sync() error { return nil }
func (f *fakeFile) Close() error {
	f.closed = true
	return nil
}

func TestImageCommandWithSimulatedSourceAndDestination(t *testing.T) {
	for _, tc := range []struct {
		name       string
		unreadable bool
		salvage    bool
		want       string
	}{
		{"complete", false, false, `"status":"complete"`},
		{"abort", true, false, `"status":"incomplete"`},
		{"salvage", true, true, `"status":"partial"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := bytes.Repeat([]byte{0x7e}, 512)
			source := &fakePhysical{Reader: bytes.NewReader(data), unreadable: tc.unreadable}
			image, mapping := &fakeFile{}, &fakeFile{}
			const output = `E:\fixture.img`
			cmd := newImage(func(n uint32) (storage.Reader, error) {
				if n != 9 {
					t.Fatalf("disk number %d", n)
				}
				return source, nil
			}, func(p storage.PhysicalReader, n uint32, path string) (imaging.File, imaging.File, error) {
				if p != source || n != 9 || path != output {
					t.Fatalf("unexpected destination request %v, %d, %s", p, n, path)
				}
				return image, mapping, nil
			})
			args := []string{"--disk", "9", "--output", output}
			if tc.salvage {
				args = append(args, "--salvage")
			}
			var stdout, stderr bytes.Buffer
			cmd.SetArgs(args)
			cmd.SetOut(&stdout)
			cmd.SetErr(&stderr)
			cmd.SilenceUsage, cmd.SilenceErrors = true, true
			err := cmd.ExecuteContext(t.Context())
			var partial partialError
			switch {
			case tc.salvage:
				if !errors.As(err, &partial) || !bytes.Equal(image.Bytes(), make([]byte, 512)) {
					t.Fatalf("salvage error %v, image length %d", err, image.Len())
				}
			case tc.unreadable:
				var gap *imaging.UnreadableRange
				if !errors.As(err, &gap) || image.Len() != 0 {
					t.Fatalf("abort error %v, image length %d", err, image.Len())
				}
			default:
				if err != nil || !bytes.Equal(image.Bytes(), data) ||
					!strings.Contains(stdout.String(), "Wrote 512 bytes") || !strings.Contains(stderr.String(), "Wrote 512 of 512 image bytes") {
					t.Fatalf("complete error %v, image length %d, stdout %q, stderr %q", err, image.Len(), stdout.String(), stderr.String())
				}
			}
			if !source.closed || !image.closed || !mapping.closed || !strings.Contains(mapping.String(), tc.want) {
				t.Fatalf("outputs not finalized: source %v, image %v, sidecar %v, map %q", source.closed, image.closed, mapping.closed, mapping.String())
			}
		})
	}
}
