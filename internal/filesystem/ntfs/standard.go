package ntfs

import (
	"encoding/binary"
	"errors"
	"fmt"
	"time"
)

type StandardInformation struct {
	Created, Modified, Changed, Accessed *time.Time
	FileAttributes                       uint32
}

func DecodeStandardInformation(value []byte) (StandardInformation, error) {
	if len(value) != 48 && len(value) != 72 {
		return StandardInformation{}, errors.New("unsupported STANDARD_INFORMATION size")
	}
	info := StandardInformation{FileAttributes: binary.LittleEndian.Uint32(value[32:36])}
	for i, dest := range []**time.Time{&info.Created, &info.Modified, &info.Changed, &info.Accessed} {
		ticks := binary.LittleEndian.Uint64(value[8*i:])
		if ticks == 0 {
			continue
		}
		const unixEpoch = 11644473600
		t := time.Unix(int64(ticks/10_000_000)-unixEpoch, int64(ticks%10_000_000)*100).UTC()
		if t.Year() > 9999 {
			return StandardInformation{}, fmt.Errorf("STANDARD_INFORMATION timestamp %d is out of range", i)
		}
		*dest = &t
	}
	return info, nil
}
