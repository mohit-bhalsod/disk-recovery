package cli

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestLSFragmentedMFT(t *testing.T) {
	le := binary.LittleEndian
	image := make([]byte, 128*512)
	copy(image[3:], "NTFS    ")
	le.PutUint16(image[11:], 512)
	image[13], image[64] = 1, 246
	le.PutUint64(image[40:], 128)
	le.PutUint64(image[48:], 4)
	le.PutUint64(image[56:], 80)
	image[510], image[511] = 0x55, 0xaa
	record := func(id, flags int, attrs ...[]byte) []byte {
		lba := 4 + 2*id
		if id >= 2 {
			lba = 30 + 2*(id-2)
		}
		raw := image[lba*512 : lba*512+1024]
		copy(raw, "FILE")
		le.PutUint16(raw[4:], 48)
		le.PutUint16(raw[6:], 3)
		le.PutUint16(raw[16:], 1)
		le.PutUint16(raw[20:], 56)
		le.PutUint16(raw[22:], uint16(flags))
		le.PutUint32(raw[28:], 1024)
		at := 56
		for _, attr := range attrs {
			copy(raw[at:], attr)
			at += len(attr)
		}
		le.PutUint32(raw[at:], 0xffffffff)
		le.PutUint32(raw[24:], uint32(at+4))
		for _, pos := range []int{48, 510, 1022} {
			le.PutUint16(raw[pos:], 123)
		}
		return raw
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
	fileName := func(parent uint64, name string) []byte {
		value := make([]byte, 66+2*len(name))
		le.PutUint64(value, parent|1<<48)
		value[64], value[65] = byte(len(name)), 1
		for i := range len(name) {
			value[66+2*i] = name[i]
		}
		return resident(0x30, value)
	}
	data := make([]byte, 72)
	le.PutUint32(data, 0x80)
	le.PutUint32(data[4:], uint32(len(data)))
	data[8] = 1
	le.PutUint64(data[24:], 37)
	le.PutUint16(data[32:], 64)
	for _, at := range []int{40, 48, 56} {
		le.PutUint64(data[at:], 19456)
	}
	copy(data[64:], []byte{0x11, 4, 4, 0x11, 34, 26, 0})
	copy(image[80*512:], record(0, 1, fileName(5, "$MFT"), data))
	for id := 1; id < 19; id++ {
		record(id, 0)
	}
	record(5, 3, fileName(5, "."))
	record(6, 3, fileName(5, "Photos"))
	record(9, 1, fileName(5, "$Secure"), resident(0x80, []byte("damaged")))
	record(10, 1, fileName(5, "$UpCase"), resident(0x80, []byte("damaged")))
	const recordSequence = uint64(1 << 48)
	list := make([]byte, 64)
	for i, item := range []struct {
		kind uint32
		id   uint64
	}{{0x30, 11}, {0x80, 8}} {
		entry := list[i*32:]
		le.PutUint32(entry, item.kind)
		le.PutUint16(entry[4:], 32)
		le.PutUint64(entry[16:], recordSequence|item.id)
	}
	extension := record(8, 1, resident(0x80, []byte{1, 2, 3}))
	le.PutUint64(extension[32:], recordSequence|11)
	record(11, 1, resident(0x20, list), fileName(6, "a.jpg"))
	record(16, 1, fileName(6, "recover.txt"), resident(0x80, []byte("recovered fixture")))
	record(17, 3, fileName(6, "Nested"))
	record(18, 1, fileName(17, "CON"), resident(0x80, []byte("nested")))
	bootstrapList := make([]byte, 64)
	for i := range 2 {
		entry := bootstrapList[i*32:]
		le.PutUint32(entry, 0x80)
		le.PutUint16(entry[4:], 32)
		le.PutUint64(entry[8:], uint64(i*4))
		le.PutUint64(entry[16:], recordSequence|uint64(i))
	}
	continuation := bytes.Clone(data)
	clear(continuation[40:])
	le.PutUint64(continuation[16:], 4)
	copy(continuation[64:], []byte{0x11, 34, 30, 0})
	le.PutUint64(data[24:], 3)
	clear(data[64:])
	copy(data[64:], []byte{0x11, 4, 4, 0})
	bitmap := resident(0xb0, []byte{0x63, 0x0f, 0x07})
	base := record(0, 1, fileName(5, "$MFT"), resident(0x20, bootstrapList), data, bitmap)
	clear(image[30*512 : 32*512]) // Unallocated record 2 has unreadable metadata.
	copy(image[80*512:], base)
	extendMFT := record(1, 1, continuation)
	le.PutUint64(extendMFT[32:], recordSequence)
	path := filepath.Join(t.TempDir(), "fragmented.img")
	for _, scenario := range []struct {
		name string
		code int
	}{{"primary", 0}, {"mirror", 3}} {
		t.Run(scenario.name, func(t *testing.T) {
			if scenario.name == "mirror" {
				image[4*512] = 0
			}
			if err := os.WriteFile(path, image, 0600); err != nil {
				t.Fatal(err)
			}
			var stdout, stderr bytes.Buffer
			code := Run(t.Context(), []string{"ls", "--image", path}, &stdout, &stderr)
			if code != scenario.code {
				t.Fatalf("exit %d, stderr %q, stdout %q", code, stderr.String(), stdout.String())
			}
			var got struct {
				Skipped uint64 `json:"skipped_records"`
				Entries []struct {
					Path string `json:"path"`
					Size uint64 `json:"logical_size_bytes"`
				} `json:"entries"`
			}
			if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if got.Skipped != 0 {
				t.Fatalf("unexpected skipped records: %s", stdout.String())
			}
			if scenario.name == "primary" {
				if runtime.GOOS == "windows" {
					directory := filepath.Join(filepath.Dir(path), "directory-recovery")
					var dirResult, dirDiag bytes.Buffer
					dirArgs := []string{"recover-dir", "--image", path, "--record", "6", "--sequence", "1", "--output", directory}
					if code := Run(t.Context(), dirArgs, &dirResult, &dirDiag); code != exitSuccess ||
						!strings.Contains(dirResult.String(), `"copied_files":2`) {
						t.Fatalf("recover-dir: exit %d, stdout %s, stderr %s", code, &dirResult, &dirDiag)
					}
					file := filepath.Join(directory, "16-0-recover.txt")
					if b, err := os.ReadFile(file); err != nil || string(b) != "recovered fixture" {
						t.Fatalf("directory recovered bytes %q, error %v", b, err)
					}
					if _, err := os.Stat(file + ".recovery.jsonl"); err != nil {
						t.Fatal(err)
					}
					if b, err := os.ReadFile(filepath.Join(directory, "17-0-Nested", "18-0-CON")); err != nil || string(b) != "nested" {
						t.Fatalf("nested recovered bytes %q, error %v", b, err)
					}
					if b, err := os.ReadFile(filepath.Join(directory, "directory.recovery.json")); err != nil ||
						!bytes.Contains(b, []byte(`"status":"complete"`)) {
						t.Fatalf("directory summary %q, error %v", b, err)
					}
					recovered := filepath.Join(filepath.Dir(path), "recovered.txt")
					var result, diagnostic bytes.Buffer
					args := []string{"recover", "--image", path, "--record", "16", "--sequence", "1", "--output", recovered}
					if code := Run(t.Context(), args, &result, &diagnostic); code != exitSuccess ||
						!strings.Contains(result.String(), `"written_bytes":17`) {
						t.Fatalf("recover: exit %d, stdout %s, stderr %s", code, &result, &diagnostic)
					}
					if b, err := os.ReadFile(recovered); err != nil || string(b) != "recovered fixture" {
						t.Fatalf("recovered bytes %q, error %v", b, err)
					}
					if b, err := os.ReadFile(recovered + ".recovery.jsonl"); err != nil ||
						!bytes.Contains(b, []byte(`"status":"started"`)) || !bytes.Contains(b, []byte(`"status":"complete"`)) {
						t.Fatalf("recovery manifest %q, error %v", b, err)
					}
					result.Reset()
					args[6] = "2"
					if code := Run(t.Context(), args, &result, &diagnostic); code != exitFailure || result.Len() != 0 ||
						!strings.Contains(diagnostic.String(), "stale") {
						t.Fatalf("stale recovery accepted: exit %d, stdout %s, stderr %s", code, &result, &diagnostic)
					}
					report := filepath.Join(filepath.Dir(path), "listing.csv")
					for i, output := range []string{report, report, path} {
						var out, diag bytes.Buffer
						status := Run(t.Context(), []string{"export", "--image", path, "--output", output}, &out, &diag)
						if i == 0 && status != exitSuccess || i > 0 && status != exitFailure || out.Len() != 0 {
							t.Fatalf("export to %q: exit %d, stdout %s, stderr %s", output, status, &out, &diag)
						}
					}
					if data, err := os.ReadFile(report); err != nil || !bytes.Contains(data, []byte("/Photos/a.jpg")) {
						t.Fatalf("file export: %q, %v", data, err)
					}
					if data, err := os.ReadFile(path); err != nil || !bytes.Equal(data, image) {
						t.Fatal("file export changed source image")
					}
				}
				for _, tc := range []struct {
					args []string
					want string
				}{
					{[]string{"tree"}, `    "a.jpg"`},
					{[]string{"search", "--name", "*.jpg"}, `"path":"/Photos/a.jpg"`},
					{[]string{"export", "--format", "csv"}, "a.jpg,1,/Photos/a.jpg"},
					{[]string{"export", "--format", "json"}, `"logical_size_bytes":3`},
				} {
					var out, diag bytes.Buffer
					args := append(tc.args, "--image", path)
					if status := Run(t.Context(), args, &out, &diag); status != 0 || !strings.Contains(out.String(), tc.want) {
						t.Fatalf("%v: exit %d, stdout %s, stderr %s", args, status, &out, &diag)
					}
				}
			}
			for _, entry := range got.Entries {
				if entry.Path == "/Photos/a.jpg" && entry.Size == 3 {
					return
				}
			}
			t.Fatalf("missing file listing: %s", stdout.String())
		})
	}
	t.Run("unreachable continuation", func(t *testing.T) {
		le.PutUint64(bootstrapList[48:], recordSequence|2)
		base := record(0, 1, fileName(5, "$MFT"), resident(0x20, bootstrapList), data, bitmap)
		copy(image[80*512:], base)
		if err := os.WriteFile(path, image, 0600); err != nil {
			t.Fatal(err)
		}
		var out, diag bytes.Buffer
		code := Run(t.Context(), []string{"ls", "--image", path}, &out, &diag)
		if code != exitFailure || out.Len() != 0 || !strings.Contains(diag.String(), "outside the established mapping") {
			t.Fatalf("exit %d, stdout %s, stderr %s", code, &out, &diag)
		}
	})
}
