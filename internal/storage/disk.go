package storage

// DiskInfo leaves unavailable properties nil.
type DiskInfo struct {
	Number             uint32  `json:"number"`
	SizeBytes          *int64  `json:"size_bytes"`
	LogicalSectorSize  *int64  `json:"logical_sector_bytes"`
	PhysicalSectorSize *int64  `json:"physical_sector_bytes"`
	BusType            *string `json:"bus_type"`
	Model              *string `json:"model"`
	Serial             *string `json:"serial"`
}

// PhysicalReader can query identity on the same open handle used for reads.
type PhysicalReader interface {
	Reader
	Identity() (DiskInfo, error)
}
