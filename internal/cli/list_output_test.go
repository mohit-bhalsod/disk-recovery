package cli

import (
	"bytes"
	"encoding/csv"
	"strings"
	"testing"

	"disk-recovery/internal/listing"
)

func TestExportEscapesSpreadsheetFormulas(t *testing.T) {
	var out bytes.Buffer
	err := writeListingCSV(&out, listingReport{Entries: []listing.Entry{{Name: " \t=1+1", Path: "/valid", Diagnostic: "@cmd"}}})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := csv.NewReader(&out).ReadAll()
	if err != nil || len(rows) != 2 || rows[1][6] != "' \t=1+1" || rows[1][8] != "/valid" || rows[1][9] != "'@cmd" {
		t.Fatalf("rows %q, error %v", rows, err)
	}
}

func TestTreeKeepsChildBeforeSibling(t *testing.T) {
	var out bytes.Buffer
	err := writeListingTree(&out, listingReport{Entries: []listing.Entry{{Path: "/a-"}, {Path: "/a/x"}, {Path: "/a", Directory: true}}})
	if err != nil || !strings.HasPrefix(out.String(), "  \"a\"/\n    \"x\"\n") {
		t.Fatalf("tree %q, error %v", &out, err)
	}
}

func TestInvalidListingOptions(t *testing.T) {
	for _, args := range [][]string{{"search", "--name", "["}, {"export", "--format", "xml"}} {
		var out, diag bytes.Buffer
		if code := Run(t.Context(), args, &out, &diag); code != exitUsage {
			t.Fatalf("%v: exit %d, stderr %s", args, code, &diag)
		}
	}
}
