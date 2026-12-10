package partition

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestSleuthKitPartitionExtents only passes temporary synthetic images to mmls.
func TestSleuthKitPartitionExtents(t *testing.T) {
	tool := os.Getenv("RECOVERY_TEST_MMLS")
	if tool == "" {
		t.Skip("set RECOVERY_TEST_MMLS to the absolute path of Sleuth Kit mmls")
	}
	if !filepath.IsAbs(tool) {
		t.Fatal("RECOVERY_TEST_MMLS must be an absolute executable path")
	}
	mbr := make([]byte, 80*512)
	mbrRecord(mbr, 0, 7, 2, 10)
	mbrRecord(mbr, 1, 0x0f, 20, 50)
	mbrRecord(mbr[20*512:], 0, 7, 1, 5)
	mbrRecord(mbr[20*512:], 1, 0x0f, 20, 25)
	mbrRecord(mbr[40*512:], 0, 0x83, 2, 7)
	for _, tc := range []struct {
		name, scheme string
		sector       int64
		image        []byte
	}{
		{"mbr-with-ebr", "dos", 512, mbr},
		{"gpt-512", "gpt", 512, gptFixture(512)},
		{"gpt-4096", "gpt", 4096, gptFixture(4096)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			image := filepath.Join(t.TempDir(), "oracle.img")
			if err := os.WriteFile(image, tc.image, 0600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			out, err := exec.CommandContext(ctx, tool, "-i", "raw", "-t", tc.scheme, "-b",
				strconv.FormatInt(tc.sector, 10), "-a", image).CombinedOutput()
			if err != nil {
				t.Fatalf("mmls: %v\n%s", err, out)
			}
			want, err := mmlsExtents(string(out))
			if err != nil {
				t.Fatal(err)
			}
			table, err := parse(t, tc.image, tc.sector, nil)
			if err != nil || len(table.Diagnostics) != 0 {
				t.Fatalf("partition table: %+v, %v", table, err)
			}
			var got []oracleExtent
			for _, p := range table.Partitions {
				got = append(got, oracleExtent{p.Offset / tc.sector, p.Size / tc.sector})
			}
			slices.SortFunc(want, compareOracleExtents)
			slices.SortFunc(got, compareOracleExtents)
			if !slices.Equal(got, want) {
				t.Fatalf("Go extents %v, mmls extents %v\n%s", got, want, out)
			}
		})
	}
}

type oracleExtent struct{ start, length int64 }

func compareOracleExtents(a, b oracleExtent) int {
	if a.start != b.start {
		return cmp.Compare(a.start, b.start)
	}
	return cmp.Compare(a.length, b.length)
}

func mmlsExtents(output string) ([]oracleExtent, error) {
	var extents []oracleExtent
	for line := range strings.Lines(output) {
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		index, ok := strings.CutSuffix(fields[0], ":")
		if _, err := strconv.Atoi(index); !ok || err != nil {
			continue
		}
		first, firstErr := strconv.ParseInt(fields[2], 10, 64)
		last, lastErr := strconv.ParseInt(fields[3], 10, 64)
		count, countErr := strconv.ParseInt(fields[4], 10, 64)
		if firstErr != nil || lastErr != nil || countErr != nil ||
			first < 0 || last < first || count <= 0 || last-first != count-1 {
			return nil, fmt.Errorf("invalid mmls extent row: %q", line)
		}
		extents = append(extents, oracleExtent{first, count})
	}
	if len(extents) == 0 {
		return nil, fmt.Errorf("mmls reported no allocated extents:\n%s", output)
	}
	return extents, nil
}
