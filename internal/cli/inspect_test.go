package cli

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInspectBackupAtExplicitImageOffset(t *testing.T) {
	const offset, sectors = 512, 64
	image := make([]byte, offset+sectors*512)
	boot := image[len(image)-512:]
	copy(boot[3:], "NTFS    ")
	binary.LittleEndian.PutUint16(boot[11:], 512)
	boot[13], boot[64] = 1, 246
	binary.LittleEndian.PutUint64(boot[40:], sectors-1)
	binary.LittleEndian.PutUint64(boot[48:], 4)
	binary.LittleEndian.PutUint64(boot[56:], 32)
	boot[510], boot[511] = 0x55, 0xaa
	path := filepath.Join(t.TempDir(), "backup.img")
	if err := os.WriteFile(path, image, 0600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := Run(t.Context(), []string{"inspect", "--image", path, "--offset", "512"}, &stdout, &stderr)
	if code != exitPartial || !strings.Contains(stdout.String(), `"offset_bytes":512`) ||
		!strings.Contains(stderr.String(), "validated NTFS backup boot sector") {
		t.Fatalf("exit %d, output %s, diagnostics %s", code, &stdout, &stderr)
	}
}
