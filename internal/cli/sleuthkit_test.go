package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"disk-recovery/internal/storage"
)

func TestSleuthKitNTFSRecovery(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("recovery destination requires Windows")
	}
	sample := os.Getenv("RECOVERY_TEST_NTFS_SAMPLE")
	bin := os.Getenv("RECOVERY_TEST_TSK_BIN")
	if sample == "" || bin == "" {
		t.Skip("set RECOVERY_TEST_NTFS_SAMPLE and RECOVERY_TEST_TSK_BIN to run the independent comparison")
	}
	if !filepath.IsAbs(sample) || !filepath.IsAbs(bin) {
		t.Fatal("Sleuth Kit comparison paths must be absolute")
	}
	dir := t.TempDir()
	image := filepath.Join(dir, "fixture.img")
	copyOracleSample(t, sample, image)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	runTSK := func(program string, extra ...string) []byte {
		t.Helper()
		args := []string{"-i", "raw", "-f", "ntfs", "-b", "512", "-o", "128"}
		var diagnostics bytes.Buffer
		cmd := exec.CommandContext(ctx, filepath.Join(bin, program+".exe"), append(args, extra...)...)
		cmd.Stderr = &diagnostics
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("%s: %v, stderr %s", program, err, &diagnostics)
		}
		return out
	}
	const expectedPath = "/test/1.txt"
	var referenceID uint64
	for line := range strings.Lines(string(runTSK("fls", "-r", "-p", image))) {
		if head, path, ok := strings.Cut(strings.TrimRight(line, "\r\n"), "\t"); ok && "/"+path == expectedPath {
			fields := strings.Fields(head)
			if len(fields) == 2 {
				id, _, _ := strings.Cut(fields[1], "-")
				referenceID, _ = strconv.ParseUint(id, 10, 64)
			}
		}
	}
	if referenceID != 43 {
		t.Fatalf("fls record ID = %d, want 43", referenceID)
	}
	expected := runTSK("icat", image, strconv.FormatUint(referenceID, 10))
	var stdout, stderr bytes.Buffer
	if status := Run(ctx, []string{"ls", "--image", image}, &stdout, &stderr); status != exitSuccess {
		t.Fatalf("listing exited %d: %s", status, &stderr)
	}
	var listing listingReport
	if err := json.Unmarshal(stdout.Bytes(), &listing); err != nil {
		t.Fatal(err)
	}
	for _, row := range listing.Entries {
		if row.Path != expectedPath {
			continue
		}
		if row.ID != referenceID || row.Size == nil || *row.Size != uint64(len(expected)) {
			t.Fatalf("listing mismatch: %+v, icat size %d", row, len(expected))
		}
		output := filepath.Join(dir, "recovered.txt")
		stdout.Reset()
		stderr.Reset()
		args := []string{"recover", "--image", image, "--record", strconv.FormatUint(row.ID, 10),
			"--sequence", strconv.Itoa(int(row.Sequence)), "--output", output}
		if status := Run(ctx, args, &stdout, &stderr); status != exitSuccess {
			t.Fatalf("recovery exited %d: %s", status, &stderr)
		}
		got, err := os.ReadFile(output)
		if err != nil || !bytes.Equal(got, expected) {
			t.Fatalf("recovered %d bytes; icat returned %d; error %v", len(got), len(expected), err)
		}
		var outcome struct {
			Status string `json:"status"`
			Hash   string `json:"sha256"`
		}
		if err := json.Unmarshal(stdout.Bytes(), &outcome); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(expected)
		if outcome.Status != "complete" || outcome.Hash != hex.EncodeToString(sum[:]) {
			t.Fatalf("recovery summary disagrees with icat: %+v", outcome)
		}
		return
	}
	t.Fatalf("listing did not contain %q", expectedPath)
}

func copyOracleSample(t *testing.T, sample, output string) {
	t.Helper()
	const size = 256 << 20
	const digest = "dcc6d5b444909d973cd6982803596d9b2c80dbf4fb18f8853e71e52d6847f146"
	source, err := storage.OpenImage(sample, 512)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	if source.Size() != size {
		t.Fatalf("oracle sample has %d bytes, expected %d", source.Size(), size)
	}
	dest, err := os.OpenFile(output, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(dest, h), io.NewSectionReader(source, 0, size))
	closeErr := dest.Close()
	if err != nil || closeErr != nil || n != size || hex.EncodeToString(h.Sum(nil)) != digest {
		t.Fatalf("oracle fixture did not match the published sample used for comparison: %d bytes, copy %v, close %v", n, err, closeErr)
	}
}
