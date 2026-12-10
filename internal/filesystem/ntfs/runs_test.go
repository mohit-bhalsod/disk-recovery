package ntfs

import (
	"bytes"
	"errors"
	"io"
	"math"
	"slices"
	"testing"

	"disk-recovery/internal/storage"
)

func TestDecodeRunsSignedAndSparse(t *testing.T) {
	pairs := []byte{0x11, 2, 10, 0x01, 1, 0x11, 3, 0xfc, 0}
	want := []Run{{VCN: 8, Length: 2, LCN: 10}, {VCN: 10, Length: 1, Sparse: true}, {VCN: 11, Length: 3, LCN: 6}}
	runs, err := DecodeRuns(pairs, 8, 13, 16)
	if err != nil || !slices.Equal(runs, want) {
		t.Fatalf("runs = %v, error = %v", runs, err)
	}
}

func TestDecodeRunsRejectsMalformedInput(t *testing.T) {
	for _, tc := range []struct {
		name string
		data []byte
		last uint64
	}{
		{"missing terminator", []byte{0x11, 2, 1}, 1},
		{"early terminator", []byte{0x11, 1, 1, 0}, 1},
		{"bad width", []byte{0x19, 0}, 1},
		{"truncated", []byte{0x21, 2, 1}, 1},
		{"negative initial delta", []byte{0x11, 2, 0xff, 0}, 1},
		{"negative minimum delta", []byte{0x81, 2, 0, 0, 0, 0, 0, 0, 0, 0x80, 0}, 1},
		{"out of volume", []byte{0x11, 2, 15, 0}, 1},
		{"zero length", []byte{0x11, 0, 1, 0}, 1},
		{"bad last VCN", []byte{0}, math.MaxUint64},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if runs, err := DecodeRuns(tc.data, 0, tc.last, 16); err == nil {
				t.Fatalf("accepted malformed runs %v", runs)
			}
		})
	}
}

type syntheticRunReader struct{ *bytes.Reader }

func (syntheticRunReader) Close() error      { return nil }
func (syntheticRunReader) SectorSize() int64 { return 512 }

func TestStreamReadsFragmentsSparseAndUninitializedBytes(t *testing.T) {
	disk := append(bytes.Repeat([]byte{0x31}, 512), bytes.Repeat([]byte{0x42}, 512)...)
	view, err := storage.NewView(syntheticRunReader{bytes.NewReader(disk)}, 0, 1024)
	if err != nil {
		t.Fatal(err)
	}
	runs := []Run{{VCN: 0, Length: 1, LCN: 1}, {VCN: 1, Length: 1, Sparse: true}, {VCN: 2, Length: 1, LCN: 0}}
	stream, err := NewStream(view, runs, 512, 1536, 1026)
	if err != nil {
		t.Fatal(err)
	}
	runs[0].LCN = 0 // The reader owns its validated snapshot.
	buf := bytes.Repeat([]byte{0xff}, 1029)
	n, err := stream.ReadAt(buf, 510)
	want := append([]byte{0x42, 0x42}, make([]byte, 512)...)
	want = append(want, 0x31, 0x31)
	want = append(want, make([]byte, 510)...)
	if n != len(want) || stream.Size() != 1536 || !errors.Is(err, io.EOF) ||
		!bytes.Equal(buf[:n], want) || !bytes.Equal(buf[n:], []byte{0xff, 0xff, 0xff}) {
		t.Fatalf("read returned %d bytes and error %v", n, err)
	}
	if _, err := NewStream(view, []Run{{VCN: 1, Length: 1}}, 512, 512, 512); err == nil {
		t.Fatal("accepted a gap in the stream")
	}
}
