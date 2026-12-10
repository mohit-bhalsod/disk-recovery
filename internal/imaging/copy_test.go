package imaging

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
)

type testImage struct {
	size int64
	read func([]byte, int64) (int, error)
}

func (s testImage) Size() int64       { return s.size }
func (s testImage) SectorSize() int64 { return 512 }
func (s testImage) Close() error      { return nil }
func (s testImage) ReadAt(p []byte, off int64) (int, error) {
	return s.read(p, off)
}

type testOutput struct {
	bytes.Buffer
	syncErr error
}

func (o *testOutput) Sync() error { return o.syncErr }

func patterned(size int) []byte {
	data := make([]byte, size)
	for i := range data {
		data[i] = byte(i%251 + 1)
	}
	return data
}

type mapRecord struct {
	Kind        string `json:"kind"`
	Status      string `json:"status"`
	Offset      int64  `json:"offset_bytes"`
	Length      int64  `json:"length_bytes"`
	Action      string `json:"action"`
	Expected    int64  `json:"expected_bytes"`
	SourceDisk  uint32 `json:"source_disk"`
	Written     int64  `json:"written_bytes"`
	ZeroFilled  int64  `json:"zero_filled_bytes"`
	Description string `json:"error"`
}

func mapRecords(t *testing.T, data *bytes.Buffer) []mapRecord {
	t.Helper()
	var records []mapRecord
	dec := json.NewDecoder(data)
	for {
		var record mapRecord
		err := dec.Decode(&record)
		if errors.Is(err, io.EOF) {
			return records
		}
		if err != nil {
			t.Fatal(err)
		}
		records = append(records, record)
	}
}

func TestCopyExactBytesAndProgress(t *testing.T) {
	data := patterned(2*chunkSize + 512)
	source := testImage{int64(len(data)), bytes.NewReader(data).ReadAt}
	var image, mapping testOutput
	var progress []int64
	summary, err := Copy(t.Context(), source, &image, &mapping, Options{SourceDisk: 7, OutputPath: "synthetic.img",
		Progress: func(written, total int64) {
			if total != int64(len(data)) {
				t.Fatalf("unexpected total %d", total)
			}
			progress = append(progress, written)
		}})
	if err != nil || summary.Written != int64(len(data)) || summary.ZeroFilled != 0 || !bytes.Equal(image.Bytes(), data) {
		t.Fatalf("copy = %+v, %v; output size %d", summary, err, image.Len())
	}
	if len(progress) != 3 || progress[0] != chunkSize || progress[1] != 2*chunkSize || progress[2] != int64(len(data)) {
		t.Fatalf("progress = %v", progress)
	}
	records := mapRecords(t, &mapping.Buffer)
	if len(records) != 2 || records[0].Kind != "header" || records[0].Expected != source.Size() ||
		records[0].SourceDisk != 7 || records[1].Status != "complete" || records[1].Written != summary.Written {
		t.Fatalf("map records = %+v", records)
	}
}

func TestCopyReadFailureAbortAndSalvage(t *testing.T) {
	const unreadableAt = 600
	const resumeAt = 1024
	data := patterned(1536)
	readErr := errors.New("simulated read failure")
	for _, salvage := range []bool{false, true} {
		t.Run(map[bool]string{false: "abort", true: "salvage"}[salvage], func(t *testing.T) {
			retries := 0
			source := testImage{int64(len(data)), func(p []byte, off int64) (int, error) {
				switch {
				case off == unreadableAt:
					retries++
					return 0, readErr
				case off < unreadableAt:
					n := copy(p, data[off:unreadableAt])
					if n < len(p) {
						return n, readErr
					}
					return n, nil
				default:
					return copy(p, data[off:]), nil
				}
			}}
			var image, mapping testOutput
			summary, err := Copy(t.Context(), source, &image, &mapping, Options{Salvage: salvage})
			records := mapRecords(t, &mapping.Buffer)
			if len(records) != 3 || records[1].Kind != "unreadable" || records[1].Offset != unreadableAt ||
				records[1].Length != resumeAt-unreadableAt || retries != sectorTries {
				t.Fatalf("records %+v, retries %d", records, retries)
			}
			if !salvage {
				var gap *UnreadableRange
				if !errors.As(err, &gap) || !errors.Is(err, readErr) || summary.Written != unreadableAt ||
					!bytes.Equal(image.Bytes(), data[:unreadableAt]) || records[1].Action != "abort" || records[2].Status != "incomplete" {
					t.Fatalf("copy = %+v, %v; records %+v", summary, err, records)
				}
				return
			}
			want := bytes.Clone(data)
			clear(want[unreadableAt:resumeAt])
			if err != nil || !bytes.Equal(image.Bytes(), want) || summary.ZeroFilled != resumeAt-unreadableAt ||
				records[1].Action != "zero_fill" || records[2].Status != "partial" || records[2].ZeroFilled != summary.ZeroFilled {
				t.Fatalf("copy = %+v, %v; records %+v", summary, err, records)
			}
		})
	}
}

func TestCopyRetriesTransientFailure(t *testing.T) {
	data := patterned(1024)
	attempts := 0
	source := testImage{int64(len(data)), func(p []byte, off int64) (int, error) {
		attempts++
		if attempts <= 2 {
			return 0, errors.New("transient error")
		}
		return bytes.NewReader(data).ReadAt(p, off)
	}}
	var image, mapping testOutput
	summary, err := Copy(t.Context(), source, &image, &mapping, Options{})
	if err != nil || summary.ZeroFilled != 0 || !bytes.Equal(image.Bytes(), data) || attempts != 4 {
		t.Fatalf("copy = %+v, %v; attempts %d", summary, err, attempts)
	}
}

func TestCopyCancellationAfterChunk(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	data := patterned(chunkSize + 512)
	source := testImage{int64(len(data)), bytes.NewReader(data).ReadAt}
	var image, mapping testOutput
	summary, err := Copy(ctx, source, &image, &mapping, Options{Progress: func(_, _ int64) { cancel() }})
	records := mapRecords(t, &mapping.Buffer)
	if !errors.Is(err, context.Canceled) || summary.Written != chunkSize || len(records) != 2 || records[1].Status != "incomplete" {
		t.Fatalf("canceled copy = %+v, %v; records %+v", summary, err, records)
	}
}

type limitedOutput struct {
	testOutput
	limit      int
	writeCalls int
}

func (o *limitedOutput) Write(p []byte) (int, error) {
	o.writeCalls++
	return o.testOutput.Write(p[:min(len(p), o.limit)])
}

func TestCopyOutputFailures(t *testing.T) {
	data := patterned(512)
	source := testImage{int64(len(data)), bytes.NewReader(data).ReadAt}
	var mapFile testOutput
	image := limitedOutput{limit: 10}
	summary, err := Copy(t.Context(), source, &image, &mapFile, Options{})
	records := mapRecords(t, &mapFile.Buffer)
	if !errors.Is(err, io.ErrShortWrite) || summary.Written != 10 || len(records) != 2 || records[1].Status != "incomplete" {
		t.Fatalf("short write = %+v, %v; records %+v", summary, err, records)
	}

	syncErr := errors.New("simulated sync failure")
	image = limitedOutput{limit: 512}
	mapFile = testOutput{syncErr: syncErr}
	if _, err := Copy(t.Context(), source, &image, &mapFile, Options{}); !errors.Is(err, syncErr) || image.writeCalls != 0 {
		t.Fatalf("map sync failure = %v; image writes %d", err, image.writeCalls)
	}

	image.syncErr, mapFile = syncErr, testOutput{}
	_, err = Copy(t.Context(), source, &image, &mapFile, Options{})
	if !errors.Is(err, syncErr) || !strings.Contains(mapFile.String(), `"status":"incomplete"`) {
		t.Fatalf("image sync failure = %v; map %s", err, mapFile.String())
	}
}

type gapSyncFailure struct {
	testOutput
	calls int
	err   error
}

func (o *gapSyncFailure) Sync() error {
	o.calls++
	if o.calls == 2 {
		return o.err
	}
	return nil
}

func TestCopyRefusesZeroFillWhenGapCannotBeSynced(t *testing.T) {
	fail := errors.New("simulated map sync failure")
	source := testImage{512, func([]byte, int64) (int, error) { return 0, io.ErrUnexpectedEOF }}
	var image testOutput
	mapping := gapSyncFailure{err: fail}
	summary, err := Copy(t.Context(), source, &image, &mapping, Options{Salvage: true})
	if !errors.Is(err, fail) || summary.Written != 0 || summary.ZeroFilled != 0 || image.Len() != 0 {
		t.Fatalf("copy = %+v, %v, image length %d", summary, err, image.Len())
	}
}
