package storage

import (
	"strings"
	"testing"
)

func TestDescriptorStrings(t *testing.T) {
	buffer := make([]byte, deviceDescriptorHeader)
	for _, tc := range []struct {
		suffix string
		offset uint32
		want   string
	}{
		{" USB  \x00remaining", deviceDescriptorHeader, "USB"},
		{"USB\x00", 0, ""},
		{"USB\x00", deviceDescriptorHeader - 1, ""},
		{"USB\x00", 1 << 31, ""},
		{"USB", deviceDescriptorHeader, ""},
		{"USB\x1b\x00", deviceDescriptorHeader, ""},
	} {
		if got := descriptorString(append(buffer, tc.suffix...), tc.offset); got != tc.want {
			t.Errorf("descriptorString(%q, %d) = %q, want %q", tc.suffix, tc.offset, got, tc.want)
		}
	}
}

func TestImageRejectsDeviceNamespaces(t *testing.T) {
	// Deliberately nonexistent names. The rejects must happen before any open.
	for _, path := range []string{`\\.\recovery-test`, `\\?\recovery-test`, `\??\recovery-test`, "//./recovery-test"} {
		if _, err := OpenImage(path, 512); err == nil || !strings.Contains(err.Error(), "device namespace") {
			t.Errorf("OpenImage(%q) error = %v", path, err)
		}
	}
}
