package ntfs

import (
	"encoding/binary"
	"testing"
	"time"
)

func TestDecodeStandardInformation(t *testing.T) {
	value := make([]byte, 72)
	binary.LittleEndian.PutUint64(value, 116444736000000001)
	binary.LittleEndian.PutUint32(value[32:], 0x20)
	got, err := DecodeStandardInformation(value)
	if err != nil || got.Created == nil || !got.Created.Equal(time.Unix(0, 100)) || got.Modified != nil || got.FileAttributes != 0x20 {
		t.Fatalf("standard information = %+v, %v", got, err)
	}
	binary.LittleEndian.PutUint64(value[8:], ^uint64(0))
	if _, err := DecodeStandardInformation(value); err == nil {
		t.Fatal("accepted out-of-range timestamp")
	}
	if _, err := DecodeStandardInformation(value[:47]); err == nil {
		t.Fatal("accepted truncated attribute")
	}
}
