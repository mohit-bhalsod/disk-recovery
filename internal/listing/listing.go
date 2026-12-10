// Package listing reconstructs paths from active NTFS record metadata.
package listing

import (
	"cmp"
	"context"
	"fmt"
	"strings"
	"time"
)

const (
	rootID       = 5
	MaxRecords   = 250000
	maxEntries   = 500000
	maxDepth     = 256
	maxPathBytes = 32768
	pathBudget   = 64 << 20
)

type Record struct {
	ID        uint64
	Sequence  uint16
	Directory bool
	Size      *uint64
	Created   *time.Time
	Modified  *time.Time
	Names     []Name
}

type Name struct {
	Value          string
	ParentID       uint64
	ParentSequence uint16
	Namespace      uint8
}

type Entry struct {
	ID         uint64     `json:"record_id"`
	Sequence   uint16     `json:"sequence"`
	Directory  bool       `json:"directory"`
	Size       *uint64    `json:"logical_size_bytes"`
	Created    *time.Time `json:"created,omitempty"`
	Modified   *time.Time `json:"modified,omitempty"`
	Name       string     `json:"name"`
	Namespace  uint8      `json:"namespace"`
	Path       string     `json:"path,omitempty"`
	Diagnostic string     `json:"diagnostic,omitempty"`
}

type node struct {
	record    *Record
	canonical *Name
	path      string
	depth     int
	err       string
}

type tree struct {
	nodes map[uint64]*node
	bytes int
}

// Build emits a row per FILE_NAME, including aliases. A directory reference
// names a record rather than a particular alias, so each descendant uses a
// deterministic canonical parent name. An unresolved row keeps its name and
// metadata with an empty path and a diagnostic.
func Build(ctx context.Context, records []Record) ([]Entry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(records) > MaxRecords {
		return nil, fmt.Errorf("listing exceeds %d records", MaxRecords)
	}
	t := tree{nodes: make(map[uint64]*node, len(records))}
	count := 0
	for i := range records {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		r := &records[i]
		if _, exists := t.nodes[r.ID]; exists {
			return nil, fmt.Errorf("duplicate record ID %d", r.ID)
		}
		t.nodes[r.ID] = &node{record: r}
		names := max(1, len(r.Names))
		if r.ID == rootID {
			names = 1
		}
		if names > maxEntries-count {
			return nil, fmt.Errorf("listing exceeds %d entries", maxEntries)
		}
		count += names
	}
	for _, n := range t.nodes {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if n.record.ID == rootID && n.record.Directory {
			n.path = "/"
			continue
		}
		if n.record.Directory {
			n.canonical = t.chooseName(n.record.Names)
		}
	}
	entries := make([]Entry, 0, count)
	for i := range records {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		r := &records[i]
		base := Entry{ID: r.ID, Sequence: r.Sequence, Directory: r.Directory, Size: r.Size,
			Created: r.Created, Modified: r.Modified}
		switch {
		case r.ID == rootID && r.Directory:
			base.Path = "/"
			entries = append(entries, base)
		case r.ID == rootID:
			base.Diagnostic = "root record is not a directory"
			entries = append(entries, base)
		case len(r.Names) == 0:
			base.Diagnostic = "record has no FILE_NAME"
			entries = append(entries, base)
		default:
			for _, name := range r.Names {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				entry := base
				entry.Name, entry.Namespace = name.Value, name.Namespace
				parent, problem := t.parent(name)
				if problem == "" {
					problem = t.resolve(parent)
				}
				if problem == "" {
					entry.Path, problem = t.join(parent, name.Value)
				}
				entry.Diagnostic = problem
				if t.bytes > pathBudget {
					return nil, fmt.Errorf("listing exceeds %d bytes of paths", pathBudget)
				}
				entries = append(entries, entry)
			}
		}
	}
	return entries, nil
}

func (t *tree) chooseName(names []Name) *Name {
	var best *Name
	bestValid := false
	for i := range names {
		candidate := &names[i]
		_, problem := t.parent(*candidate)
		valid := problem == ""
		if best == nil || valid && !bestValid || valid == bestValid && compareNames(*candidate, *best) < 0 {
			best, bestValid = candidate, valid
		}
	}
	return best
}

func compareNames(a, b Name) int {
	rank := func(namespace uint8) int {
		switch namespace {
		case 1, 3: // Win32 or Win32 and DOS
			return 0
		case 0: // POSIX
			return 1
		default: // DOS alias
			return 2
		}
	}
	if c := cmp.Compare(rank(a.Namespace), rank(b.Namespace)); c != 0 {
		return c
	}
	if c := strings.Compare(a.Value, b.Value); c != 0 {
		return c
	}
	if c := cmp.Compare(a.ParentID, b.ParentID); c != 0 {
		return c
	}
	return cmp.Compare(a.ParentSequence, b.ParentSequence)
}

func (t *tree) parent(name Name) (*node, string) {
	if name.Value == "" || name.Value == "." || name.Value == ".." || strings.ContainsAny(name.Value, "/\\\x00") {
		return nil, "invalid path component"
	}
	if name.Namespace > 3 {
		return nil, "invalid FILE_NAME namespace"
	}
	p, found := t.nodes[name.ParentID]
	switch {
	case !found:
		return nil, "missing parent record"
	case p.record.Sequence != name.ParentSequence:
		return nil, "stale parent reference"
	case !p.record.Directory:
		return nil, "parent record is not a directory"
	default:
		return p, ""
	}
}

func (t *tree) join(parent *node, name string) (string, string) {
	separator := "/"
	if parent.path == "/" {
		separator = ""
	}
	prefixLength := len(parent.path) + len(separator)
	if parent.depth >= maxDepth || len(name) > maxPathBytes-prefixLength {
		return "", "path exceeds reconstruction limit"
	}
	t.bytes += prefixLength + len(name)
	return parent.path + separator + name, ""
}

func (t *tree) resolve(start *node) string {
	if start.path != "" || start.err != "" {
		return start.err
	}
	var trail []*node
	seen := make(map[uint64]bool)
	current := start
	problem := ""
	for current.path == "" && current.err == "" {
		if len(trail) >= maxDepth {
			// A suffix of this chain may still resolve on its own.
			return "path exceeds reconstruction limit"
		}
		if seen[current.record.ID] {
			problem = "cyclic parent references"
			break
		}
		seen[current.record.ID] = true
		trail = append(trail, current)
		if current.canonical == nil {
			problem = "parent directory has no FILE_NAME"
			break
		}
		next, issue := t.parent(*current.canonical)
		if issue != "" {
			problem = issue
			break
		}
		current = next
	}
	if problem == "" {
		problem = current.err
	}
	for i := len(trail) - 1; i >= 0; i-- {
		child := trail[i]
		if problem == "" {
			child.path, problem = t.join(current, child.canonical.Value)
			child.depth = current.depth + 1
		}
		child.err = problem
		current = child
	}
	return start.err
}
