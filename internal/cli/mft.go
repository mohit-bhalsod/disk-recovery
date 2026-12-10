package cli

import (
	"encoding/json"
	"errors"
	"fmt"

	"disk-recovery/internal/filesystem/ntfs"
	"disk-recovery/internal/partition"
	"disk-recovery/internal/storage"

	"github.com/spf13/cobra"
)

type mftAttribute struct {
	Type             uint32  `json:"type"`
	Name             string  `json:"name,omitempty"`
	Flags            uint16  `json:"flags"`
	Resident         bool    `json:"resident"`
	FirstVCN         *uint64 `json:"first_vcn,omitempty"`
	LastVCN          *uint64 `json:"last_vcn,omitempty"`
	AllocatedBytes   uint64  `json:"allocated_bytes"`
	LogicalBytes     uint64  `json:"logical_bytes"`
	InitializedBytes uint64  `json:"initialized_bytes"`
}

type mftName struct {
	Name           string `json:"name"`
	Namespace      uint8  `json:"namespace"`
	ParentRecord   uint64 `json:"parent_record"`
	ParentSequence uint16 `json:"parent_sequence"`
}

type mftReport struct {
	Partition    int            `json:"partition"`
	Record       uint64         `json:"record"`
	Sequence     uint16         `json:"sequence"`
	Flags        uint16         `json:"flags"`
	InUse        bool           `json:"in_use"`
	Directory    bool           `json:"directory"`
	BaseRecord   *uint64        `json:"base_record,omitempty"`
	BaseSequence *uint16        `json:"base_sequence,omitempty"`
	UsedMirror   bool           `json:"used_mft_mirror"`
	Attributes   []mftAttribute `json:"attributes"`
	Names        []mftName      `json:"names"`
	Diagnostics  []string       `json:"diagnostics,omitempty"`
}

func newMFT() *cobra.Command {
	var id uint64
	cmd := newVolumeCommand("mft", "Inspect NTFS FILE record metadata as JSON",
		func(cmd *cobra.Command, p partition.Partition, volume *storage.View, g ntfs.Geometry) error {
			mft, err := ntfs.OpenMFT(volume, g)
			if err != nil {
				return err
			}
			record, err := mft.ReadRecord(id)
			if err != nil {
				return fmt.Errorf("inspect MFT record %d: %w", id, err)
			}
			report := describeMFTRecord(p.Number, id, record, mft.UsedMirror)
			if err := json.NewEncoder(cmd.OutOrStdout()).Encode(report); err != nil {
				return err
			}
			if len(report.Diagnostics) != 0 {
				return partialError{fmt.Errorf("MFT record %d has partial results: %s", id, report.Diagnostics[0])}
			}
			return nil
		})
	cmd.Flags().Uint64Var(&id, "record", 0, "MFT record number (required)")
	cmd.Args = func(cmd *cobra.Command, args []string) error {
		if err := noArgs(cmd, args); err != nil {
			return err
		}
		if !cmd.Flags().Changed("record") {
			return usageError{errors.New("--record N is required")}
		}
		return nil
	}
	return cmd
}

func describeMFTRecord(partitionNumber int, id uint64, record ntfs.Record, usedMirror bool) mftReport {
	const recordMask = (1 << 48) - 1
	report := mftReport{
		Partition: partitionNumber, Record: id, Sequence: record.Sequence, Flags: record.Flags,
		InUse: record.Flags&1 != 0, Directory: record.Flags&2 != 0, UsedMirror: usedMirror,
		Attributes: make([]mftAttribute, 0, len(record.Attributes)), Names: []mftName{},
	}
	if record.Base != 0 {
		base, sequence := record.Base&recordMask, uint16(record.Base>>48)
		report.BaseRecord, report.BaseSequence = &base, &sequence
	}
	if usedMirror {
		report.Diagnostics = append(report.Diagnostics, "MFT bootstrap used the mirror")
	}
	for _, attr := range record.Attributes {
		entry := mftAttribute{
			Type: attr.Type, Name: attr.Name, Flags: attr.Flags, Resident: attr.Resident,
			AllocatedBytes: attr.AllocatedSize, LogicalBytes: attr.DataSize, InitializedBytes: attr.InitializedSize,
		}
		if !attr.Resident {
			first, last := attr.FirstVCN, attr.LastVCN
			entry.FirstVCN, entry.LastVCN = &first, &last
		}
		report.Attributes = append(report.Attributes, entry)
		if attr.Type == 0x20 {
			report.Diagnostics = append(report.Diagnostics, "record contains an attribute list; this view describes attributes in the selected FILE record")
		}
		if attr.Type != 0x30 {
			continue
		}
		if !attr.Resident {
			report.Diagnostics = append(report.Diagnostics, "nonresident FILE_NAME cannot be decoded")
			continue
		}
		name, err := ntfs.DecodeFileName(attr.Value)
		if err != nil {
			report.Diagnostics = append(report.Diagnostics, fmt.Sprintf("invalid FILE_NAME: %v", err))
			continue
		}
		report.Names = append(report.Names, mftName{name.Name, name.Namespace, name.Parent & recordMask, uint16(name.Parent >> 48)})
	}
	return report
}
