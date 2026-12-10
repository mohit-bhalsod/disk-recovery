package recovery

import (
	"fmt"
	"strings"
	"unicode"
)

// DirectoryName makes sibling names distinct even on case-insensitive
// destinations. The ordinal distinguishes multiple names of the same record.
func DirectoryName(name string, record uint64, ordinal int) string {
	var safe strings.Builder
	for i, r := range []rune(name) {
		if i == 96 {
			break
		}
		if unicode.IsControl(r) || strings.ContainsRune(`<>:"/\|?*`, r) {
			r = '_'
		}
		safe.WriteRune(r)
	}
	component := strings.TrimRight(safe.String(), ". ")
	if component == "" {
		component = "_"
	}
	return fmt.Sprintf("%d-%d-%s", record, ordinal, component)
}
