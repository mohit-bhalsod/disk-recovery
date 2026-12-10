package cli

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"disk-recovery/internal/imaging"
	"disk-recovery/internal/listing"
	"disk-recovery/internal/storage"

	"github.com/spf13/cobra"
)

func newTree() *cobra.Command {
	return newListingCommand("tree", "Render reconstructed NTFS paths as a tree", writeListingTree)
}

func writeListingTree(out io.Writer, report listingReport) error {
	slices.SortStableFunc(report.Entries, func(a, b listing.Entry) int {
		if a.Path == "" && b.Path != "" {
			return 1
		}
		if b.Path == "" && a.Path != "" {
			return -1
		}
		// Place every subtree immediately after its parent, even when a
		// sibling's name sorts before '/'.
		return comparePaths(a.Path, b.Path)
	})
	for _, entry := range report.Entries {
		var err error
		switch entry.Path {
		case "/":
			_, err = fmt.Fprintln(out, "/")
		case "":
			_, err = fmt.Fprintf(out, "[unresolved record %d] %q (%s)\n", entry.ID, entry.Name, entry.Diagnostic)
		default:
			suffix := ""
			if entry.Directory {
				suffix = "/"
			}
			_, err = fmt.Fprintf(out, "%s%q%s\n", strings.Repeat("  ", strings.Count(entry.Path, "/")), path.Base(entry.Path), suffix)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func comparePaths(a, b string) int {
	for a != b {
		headA, tailA, _ := strings.Cut(a, "/")
		headB, tailB, _ := strings.Cut(b, "/")
		if headA != headB {
			return strings.Compare(headA, headB)
		}
		a, b = tailA, tailB
	}
	return 0
}

func newSearch() *cobra.Command {
	var pattern string
	cmd := newListingCommand("search", "Find active NTFS names matching a case-sensitive glob", func(out io.Writer, report listingReport) error {
		report.Entries = slices.DeleteFunc(report.Entries, func(e listing.Entry) bool {
			match, _ := path.Match(pattern, e.Name)
			return !match || e.Name == ""
		})
		return writeListingJSON(out, report)
	})
	cmd.Flags().StringVar(&pattern, "name", "", "case-sensitive filename glob")
	cmd.Args = func(cmd *cobra.Command, args []string) error {
		if err := noArgs(cmd, args); err != nil {
			return err
		}
		if _, err := path.Match(pattern, ""); pattern == "" || len(pattern) > 4096 || strings.Contains(pattern, "/") || err != nil {
			return usageError{errors.New("--name requires a valid filename glob")}
		}
		return nil
	}
	return cmd
}

func newExport() *cobra.Command {
	var format, output string
	cmd := newSourceListingCommand("export", "Export the NTFS listing as CSV or JSON", func(out io.Writer, src storage.Reader, report listingReport) error {
		write := writeListingJSON
		if format == "csv" {
			write = writeListingCSV
		}
		if output != "" {
			err := imaging.WriteReport(src, output, func(file io.Writer) error { return write(file, report) })
			if errors.Is(err, imaging.ErrDestinationPath) {
				return usageError{err}
			}
			return err
		}
		return write(out, report)
	})
	cmd.Flags().StringVar(&format, "format", "csv", "output format (csv or json)")
	cmd.Flags().StringVar(&output, "output", "", "new file at an absolute Windows drive-letter path")
	cmd.Args = func(cmd *cobra.Command, args []string) error {
		if err := noArgs(cmd, args); err != nil {
			return err
		}
		if format != "csv" && format != "json" {
			return usageError{errors.New("--format must be csv or json")}
		}
		if cmd.Flags().Changed("output") && output == "" {
			return usageError{errors.New("--output requires a path")}
		}
		return nil
	}
	return cmd
}

func writeListingCSV(out io.Writer, report listingReport) error {
	w := csv.NewWriter(out)
	if err := w.Write([]string{"record_id", "sequence", "directory", "logical_size_bytes", "created", "modified", "name", "namespace", "path", "diagnostic"}); err != nil {
		return err
	}
	for _, entry := range report.Entries {
		size := ""
		if entry.Size != nil {
			size = strconv.FormatUint(*entry.Size, 10)
		}
		if err := w.Write([]string{strconv.FormatUint(entry.ID, 10), strconv.FormatUint(uint64(entry.Sequence), 10),
			strconv.FormatBool(entry.Directory), size, listingTimestamp(entry.Created), listingTimestamp(entry.Modified),
			csvText(entry.Name), strconv.Itoa(int(entry.Namespace)), csvText(entry.Path), csvText(entry.Diagnostic)}); err != nil {
			return err
		}
	}
	w.Flush()
	return w.Error()
}

func listingTimestamp(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.Format(time.RFC3339Nano)
}

func csvText(s string) string {
	trimmed := strings.TrimLeftFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) || r == '\uFEFF' })
	first, _ := utf8.DecodeRuneInString(trimmed)
	if s != trimmed || strings.ContainsRune("=+-@＝＋－＠", first) {
		return "'" + s
	}
	return s
}
