package listing

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestBuildKeepsHardLinksAndDirectoryAliases(t *testing.T) {
	size := uint64(138)
	created := time.Unix(100, 0).UTC()
	rows, err := Build(t.Context(), []Record{
		{ID: 11, Sequence: 1, Size: &size, Created: &created, Names: []Name{
			{"photo.jpg", 10, 7, 1},
			{"archived.jpg", 5, 2, 3},
		}},
		{ID: 10, Sequence: 7, Directory: true, Names: []Name{
			{"PHOTOS~1", 5, 2, 2},
			{"Photos 2026", 5, 2, 1},
		}},
		{ID: 5, Sequence: 2, Directory: true, Names: []Name{{".", 5, 2, 3}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, r := range rows {
		if r.Diagnostic != "" {
			t.Fatalf("unexpected diagnostic: %+v", r)
		}
		paths = append(paths, r.Path)
	}
	if want := []string{"/Photos 2026/photo.jpg", "/archived.jpg", "/PHOTOS~1", "/Photos 2026", "/"}; !slices.Equal(paths, want) {
		t.Fatalf("paths %q, want %q", paths, want)
	}
	if rows[0].Size == nil || *rows[0].Size != size || rows[0].Created == nil || !rows[0].Created.Equal(created) ||
		rows[0].ID != 11 || rows[0].Sequence != 1 || rows[0].Namespace != 1 || rows[1].Namespace != 3 {
		t.Fatalf("entry metadata = %+v, %+v", rows[0], rows[1])
	}
}

func TestBuildDiagnostics(t *testing.T) {
	rows, err := Build(t.Context(), []Record{
		{ID: 5, Sequence: 2, Directory: true},
		{ID: 6, Sequence: 1, Names: []Name{{"lost", 99, 1, 0}}},
		{ID: 7, Sequence: 1, Names: []Name{{"stale", 5, 99, 1}}},
		{ID: 8, Sequence: 1, Directory: true, Names: []Name{{"cycle-a", 9, 1, 1}}},
		{ID: 9, Sequence: 1, Directory: true, Names: []Name{{"cycle-b", 8, 1, 1}}},
		{ID: 10, Sequence: 1, Names: []Name{{"child", 8, 1, 1}}},
		{ID: 11, Sequence: 1, Names: []Name{{"orphan", 6, 1, 1}}},
		{ID: 12, Sequence: 1, Names: []Name{{"..", 5, 2, 1}}},
		{ID: 13, Sequence: 1, Names: []Name{{"bad-namespace", 5, 2, 4}}},
		{ID: 14, Sequence: 1},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"", "missing parent record", "stale parent reference", "cyclic parent references",
		"cyclic parent references", "cyclic parent references", "parent record is not a directory",
		"invalid path component", "invalid FILE_NAME namespace", "record has no FILE_NAME"}
	for i, diagnostic := range want {
		if rows[i].Diagnostic != diagnostic || diagnostic != "" && rows[i].Path != "" {
			t.Errorf("entry %d = %+v, want diagnostic %q", i, rows[i], diagnostic)
		}
	}
}

func TestBuildPrefersLiveDirectoryAlias(t *testing.T) {
	rows, err := Build(t.Context(), []Record{
		{ID: 5, Sequence: 2, Directory: true},
		{ID: 6, Sequence: 3, Directory: true, Names: []Name{
			{"Stale preferred", 5, 1, 1},
			{"LIVE~1", 5, 2, 2},
		}},
		{ID: 7, Sequence: 1, Names: []Name{{"child", 6, 3, 1}}},
	})
	if err != nil || rows[1].Path != "" || rows[2].Path != "/LIVE~1" || rows[3].Path != "/LIVE~1/child" {
		t.Fatalf("rows %+v, error %v", rows, err)
	}
}

func TestBuildRejectsDuplicateAndRespectsCancellation(t *testing.T) {
	if _, err := Build(t.Context(), []Record{{ID: 4}, {ID: 4}}); err == nil {
		t.Fatal("accepted a duplicate record")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Build(ctx, []Record{{ID: 5}}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Build = %v", err)
	}
}

func TestBuildBoundsDepth(t *testing.T) {
	records := []Record{{ID: 5, Sequence: 1, Directory: true}}
	// Visit the deepest directory first so the test also covers the case
	// where the cache contains no shorter ancestor paths.
	for i := maxDepth + 1; i > 0; i-- {
		id := uint64(5 + i)
		records = append(records, Record{ID: id, Sequence: 1, Directory: true,
			Names: []Name{{fmt.Sprintf("dir-%d", id), id - 1, 1, 1}}})
	}
	rows, err := Build(t.Context(), records)
	if err != nil || rows[1].Path != "" || !strings.Contains(rows[1].Diagnostic, "limit") ||
		rows[2].Path == "" || rows[2].Diagnostic != "" {
		t.Fatalf("deepest rows %+v, error %v", rows[:3], err)
	}
}

func TestBuildBoundsRecordsAndEntries(t *testing.T) {
	if _, err := Build(t.Context(), make([]Record, MaxRecords+1)); err == nil {
		t.Fatal("record limit was ignored")
	}
	if _, err := Build(t.Context(), []Record{{ID: 6, Names: make([]Name, maxEntries+1)}}); err == nil {
		t.Fatal("entry limit was ignored")
	}
}

func TestBuildReportsUnusableRootOrComponent(t *testing.T) {
	rows, err := Build(t.Context(), []Record{
		{ID: 5, Sequence: 1},
		{ID: 6, Sequence: 1, Names: []Name{{"valid", 5, 1, 1}}},
	})
	if err != nil || len(rows) != 2 || rows[0].Diagnostic != "root record is not a directory" ||
		rows[1].Diagnostic != "parent record is not a directory" {
		t.Fatalf("malformed root rows %+v, error %v", rows, err)
	}
	rows, err = Build(t.Context(), []Record{
		{ID: 5, Sequence: 1, Directory: true},
		{ID: 6, Sequence: 1, Names: []Name{{"dir\\file", 5, 1, 1}, {strings.Repeat("x", maxPathBytes), 5, 1, 1}}},
	})
	if err != nil || len(rows) != 3 || rows[1].Diagnostic != "invalid path component" ||
		rows[2].Diagnostic != "path exceeds reconstruction limit" {
		t.Fatalf("unusable name rows: %d, error %v", len(rows), err)
	}
}
