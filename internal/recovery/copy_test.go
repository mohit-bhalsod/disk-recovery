package recovery

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"testing"
)

func TestCopyVerifiesLengthAndHash(t *testing.T) {
	input := bytes.Repeat([]byte("fixture"), 200000)
	var dst bytes.Buffer
	result, err := Copy(t.Context(), bytes.NewReader(input), int64(len(input)), &dst)
	if err != nil || !bytes.Equal(input, dst.Bytes()) || result.Written != int64(len(input)) ||
		result.SHA256 != fmt.Sprintf("%x", sha256.Sum256(input)) {
		t.Fatalf("result %+v, error %v", result, err)
	}
}

func TestCopyNeverFillsUnreadableBytes(t *testing.T) {
	var dst bytes.Buffer
	result, err := Copy(t.Context(), bytes.NewReader([]byte("short")), 512, &dst)
	if !errors.Is(err, io.EOF) || result.Written != 0 || result.SHA256 != "" || dst.Len() != 0 {
		t.Fatalf("result %+v, %d output bytes, error %v", result, dst.Len(), err)
	}
	var gap *ReadFailure
	if !errors.As(err, &gap) || gap.Offset != 5 || gap.Length != 507 {
		t.Fatalf("unexpected unreadable range: %+v", gap)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Copy(ctx, bytes.NewReader(nil), 0, &dst); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled copy error %v", err)
	}
}
