package listing

import (
	"strconv"
	"testing"
)

func BenchmarkBuild100KRecords(b *testing.B) {
	const count = 100000
	records := make([]Record, count)
	records[0] = Record{ID: 5, Sequence: 1, Directory: true}
	for i := 1; i < count; i++ {
		parent, directory, prefix := uint64(5), i <= 1000, "dir-"
		if !directory {
			parent = uint64(6 + i%1000)
			prefix = "file-"
		}
		records[i] = Record{ID: uint64(5 + i), Sequence: 1, Directory: directory,
			Names: []Name{{Value: prefix + strconv.Itoa(i), ParentID: parent, ParentSequence: 1, Namespace: 1}}}
	}
	b.ReportAllocs()
	for b.Loop() {
		entries, err := Build(b.Context(), records)
		if err != nil || len(entries) != count || entries[count-1].Path == "" {
			b.Fatalf("listing returned %d entries, error %v", len(entries), err)
		}
	}
}
