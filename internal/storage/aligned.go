package storage

import (
	"fmt"
	"io"
	"unsafe"
)

// readAligned reads via an adapter that accepts only sector-aligned requests.
// The caller supplies validated geometry and serializes access to the adapter.
func readAligned(read io.ReaderAt, p []byte, off, size, sector int64) (int, error) {
	window, err := readWindow(p, off, size)
	if err != nil || len(window) == 0 {
		return 0, err
	}

	// Align the address as well as the offset and transfer size. Limit each
	// request and reuse the bounce buffer even when the caller needs many sectors.
	payloadSize := min(int64(MaxSectorSize), int64(len(window)))
	payloadSize = min(int64(MaxSectorSize), payloadSize+off%sector)
	bufferSize := (payloadSize + sector - 1) / sector * sector
	buffer := make([]byte, bufferSize+MaxSectorSize-1)
	address := uintptr(unsafe.Pointer(&buffer[0]))
	padding := (MaxSectorSize - address%MaxSectorSize) % MaxSectorSize
	bounce := buffer[padding : padding+uintptr(bufferSize)]

	copied := 0
	for copied < len(window) {
		position := off + int64(copied)
		skip := position % sector
		needed := min(bufferSize, skip+int64(len(window)-copied))
		alignedLength := (needed + sector - 1) / sector * sector
		n, readErr := read.ReadAt(bounce[:alignedLength], position-skip)
		if n < 0 || int64(n) > alignedLength {
			return copied, fmt.Errorf("invalid read count %d for %d-byte raw read", n, alignedLength)
		}
		if int64(n) > skip {
			copied += copy(window[copied:], bounce[skip:n])
		}
		if _, err := readResult(n, int(alignedLength), int(alignedLength), readErr); err != nil {
			return copied, err
		}
	}
	return readResult(copied, len(window), len(p), nil)
}
