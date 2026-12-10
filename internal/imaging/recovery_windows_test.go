package imaging

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestRecoveryPublishesOnlySuccessfulCopies(t *testing.T) {
	dir := t.TempDir()
	parent, err := openDirectory(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(parent)
	journal := func(w io.Writer, status string, _ error) error {
		_, err := fmt.Fprintln(w, status)
		return err
	}
	injected := errors.New("unreadable source")
	for _, tc := range []struct {
		name         string
		exists, fail bool
		expected     string
	}{
		{"success.bin", false, false, "payload"},
		{"existing.bin", true, false, "original"},
		{"bad.bin", false, true, ""},
	} {
		path := filepath.Join(dir, tc.name)
		if tc.exists {
			if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		err := writeRecoveryAt(parent, tc.name, func(out io.Writer) error {
			if _, err := os.Stat(path); !tc.exists && !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("final output visible during copy: %v", err)
			}
			if _, err := io.WriteString(out, "payload"); err != nil {
				return err
			}
			if tc.fail {
				return injected
			}
			return nil
		}, journal)
		if (err != nil) != (tc.exists || tc.fail) || tc.fail && !errors.Is(err, injected) {
			t.Fatalf("%s: %v", tc.name, err)
		}
		payload, readErr := os.ReadFile(path)
		if tc.fail && !errors.Is(readErr, os.ErrNotExist) || !tc.fail && (readErr != nil || string(payload) != tc.expected) {
			t.Fatalf("%s: %q, %v", tc.name, payload, readErr)
		}
		expected := "started\ncomplete\n"
		if tc.exists || tc.fail {
			expected = "started\nincomplete\n"
		}
		data, err := os.ReadFile(path + ".recovery.jsonl")
		if err != nil || string(data) != expected {
			t.Fatalf("manifest %q, %v", data, err)
		}
	}
	left, err := filepath.Glob(filepath.Join(dir, "*.partial"))
	if err != nil || len(left) != 0 {
		t.Fatalf("leftover staging files %v, %v", left, err)
	}
}
