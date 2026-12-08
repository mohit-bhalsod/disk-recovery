package cli

import (
	"bytes"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSectorDumpOfSyntheticImage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "synthetic.img")
	data := make([]byte, 2*4096)
	for i := range data {
		data[i] = byte(i % 251)
	}
	copy(data[4096:], "Second sector")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	args := []string{"sectors", "--image", path, "--sector-size", "4096", "--start", "1"}
	if code := Run(t.Context(), args, &stdout, &stderr); code != exitSuccess || stderr.Len() != 0 {
		t.Fatalf("exit %d, diagnostics %q", code, stderr.String())
	}
	want := "Sector 1 (byte offset 0x1000)\n" + hex.Dump(data[4096:])
	if stdout.String() != want {
		t.Fatal("sector dump differs from synthetic image")
	}
}

func TestSectorDumpPartial(t *testing.T) {
	path := filepath.Join(t.TempDir(), "short.img")
	data := []byte("hello")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := Run(t.Context(), []string{"sectors", "--image", path}, &stdout, &stderr)
	if code != exitPartial || stdout.String() != "Sector 0 (byte offset 0x0)\n"+hex.Dump(data) ||
		!strings.Contains(stderr.String(), "unreadable byte range [5, 512)") {
		t.Fatalf("exit %d, output %q, diagnostics %q", code, stdout.String(), stderr.String())
	}
}

func TestUsageErrors(t *testing.T) {
	for _, args := range [][]string{
		{"unknown"},
		{"disk", "unknown"},
		{"help", "unknown"},
		{"disk", "info"},
		{"sectors"},
		{"sectors", "--image", "example.img", "--disk", "0"},
		{"sectors", "--image="},
		{"sectors", "--image", "example.img", "--count", "17"},
		{"sectors", "--image", "example.img", "--start", "-1"},
		{"sectors", "--image", "example.img", "--count", "non-numeric"},
		{"sectors", "--image", "example.img", "--sector-size", "513"},
		{"sectors", "--disk", "0", "--sector-size", "512"},
		{"sectors", "--unknown"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := Run(t.Context(), args, &stdout, &stderr)
			if code != exitUsage || stdout.Len() != 0 || stderr.Len() == 0 {
				t.Fatalf("exit %d, output %q, diagnostics %q", code, stdout.String(), stderr.String())
			}
		})
	}
}

func TestHelpAndVersion(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{nil, "sectors"},
		{[]string{"--version"}, version},
		{[]string{"sectors", "--help"}, "--sector-size"},
		{[]string{"help", "disk", "info"}, "--disk"},
	} {
		var stdout, stderr bytes.Buffer
		code := Run(t.Context(), tc.args, &stdout, &stderr)
		if code != exitSuccess || !strings.Contains(stdout.String(), tc.want) || stderr.Len() != 0 {
			t.Fatalf("%v: exit %d, output %q, diagnostics %q", tc.args, code, stdout.String(), stderr.String())
		}
	}
}
