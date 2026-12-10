package recovery

import (
	"strings"
	"testing"
	"unicode/utf16"
)

func TestDirectoryNameMakesUnsafeNamesAndCollisionsSafe(t *testing.T) {
	if got := DirectoryName(`..\CON:stream. `, 42, 0); got != "42-0-.._CON_stream" {
		t.Fatalf("unsafe name mapped to %q", got)
	}
	if strings.EqualFold(DirectoryName("a.txt", 42, 0), DirectoryName("A.TXT", 42, 1)) ||
		strings.EqualFold(DirectoryName("a.txt", 42, 0), DirectoryName("A.TXT", 43, 0)) {
		t.Fatal("case-insensitive output collision")
	}
	if got := DirectoryName(strings.Repeat("🧪", 256), ^uint64(0), 10000) + ".recovery.jsonl"; len(utf16.Encode([]rune(got))) > 255 {
		t.Fatalf("sidecar name is too long: %q", got)
	}
}
