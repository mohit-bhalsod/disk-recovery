package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"disk-recovery/internal/filesystem/ntfs"
	"disk-recovery/internal/listing"
	"disk-recovery/internal/partition"
	"disk-recovery/internal/storage"

	"github.com/spf13/cobra"
)

func newLS() *cobra.Command {
	return newListingCommand("ls", "List active NTFS names, paths, and logical sizes as JSON", writeListingJSON)
}

type listingReport struct {
	Entries     []listing.Entry `json:"entries"`
	Total       uint64          `json:"total_records"`
	Scanned     uint64          `json:"scanned_records"`
	Skipped     uint64          `json:"skipped_records"`
	Unresolved  int             `json:"unresolved_entries"`
	UsedMirror  bool            `json:"used_mft_mirror"`
	Diagnostics []string        `json:"diagnostics,omitempty"`
}

func writeListingJSON(out io.Writer, report listingReport) error {
	return json.NewEncoder(out).Encode(report)
}

func newListingCommand(name, description string, render func(io.Writer, listingReport) error) *cobra.Command {
	return newSourceListingCommand(name, description, func(out io.Writer, _ storage.Reader, report listingReport) error {
		return render(out, report)
	})
}

func newSourceListingCommand(name, description string, render func(io.Writer, storage.Reader, listingReport) error) *cobra.Command {
	return newSourceVolumeCommand(name, description,
		func(cmd *cobra.Command, src storage.Reader, _ partition.Partition, volume *storage.View, g ntfs.Geometry) error {
			mft, err := ntfs.OpenMFT(volume, g)
			if err != nil {
				return err
			}
			var records []listing.Record
			var scanned, skipped uint64
			var nameBytes int
			var details []string
			limit := min(mft.Count(), uint64(listing.MaxRecords))
			bitmap, bitmapErr := mft.AllocationPrefix(limit)
			if bitmapErr != nil {
				details = append(details, fmt.Sprintf("MFT allocation bitmap: %v; scanning all slots", bitmapErr))
			}
			for scanned < limit && nameBytes < 32<<20 {
				if err := cmd.Context().Err(); err != nil {
					return err
				}
				id := scanned
				scanned++
				if !ntfs.RecordAllocated(bitmap, id) {
					continue
				}
				record, err := mft.ReadResolvedRecord(id)
				if err == nil && (record.Flags&1 == 0 || record.Base != 0) {
					continue
				}
				var r listing.Record
				if err == nil {
					r, err = listingRecord(id, record)
				}
				if err != nil {
					skipped++
					if len(details) < 16 {
						details = append(details, fmt.Sprintf("record %d: %v", id, err))
					}
					continue
				}
				if id >= 12 && id < 16 && len(r.Names) == 0 {
					continue // Allocated placeholders for reserved MFT records.
				}
				for _, name := range r.Names {
					nameBytes += len(name.Value) + 64
				}
				records = append(records, r)
			}
			entries, err := listing.Build(cmd.Context(), records)
			if err != nil {
				return err
			}
			var unresolved int
			for _, entry := range entries {
				if entry.Diagnostic != "" {
					unresolved++
				}
			}
			partial := skipped != 0 || scanned != mft.Count() || unresolved != 0 || mft.UsedMirror || bitmapErr != nil
			result := listingReport{entries, mft.Count(), scanned, skipped, unresolved, mft.UsedMirror, details}
			if err := render(cmd.OutOrStdout(), src, result); err != nil {
				return err
			}
			if partial {
				return partialError{fmt.Errorf("incomplete NTFS listing: scanned %d of %d MFT records, skipped %d, unresolved names %d, used MFT mirror %t",
					scanned, mft.Count(), skipped, unresolved, mft.UsedMirror)}
			}
			return nil
		})
}

func listingRecord(id uint64, record ntfs.Record) (listing.Record, error) {
	entry := listing.Record{ID: id, Sequence: record.Sequence, Directory: record.Flags&2 != 0}
	var standardSeen bool
	for _, attr := range record.Attributes {
		switch attr.Type {
		case 0x10:
			if standardSeen || !attr.Resident || attr.Name != "" {
				return listing.Record{}, errors.New("invalid STANDARD_INFORMATION attributes")
			}
			standardSeen = true
			info, err := ntfs.DecodeStandardInformation(attr.Value)
			if err != nil {
				return listing.Record{}, err
			}
			entry.Created, entry.Modified = info.Created, info.Modified
		case 0x20:
			return listing.Record{}, errors.New("attribute lists are unsupported")
		case 0x30:
			if !attr.Resident {
				return listing.Record{}, errors.New("nonresident FILE_NAME is unsupported")
			}
			name, err := ntfs.DecodeFileName(attr.Value)
			if err != nil {
				return listing.Record{}, err
			}
			entry.Names = append(entry.Names, listing.Name{Value: name.Name, ParentID: name.Parent & ((1 << 48) - 1),
				ParentSequence: uint16(name.Parent >> 48), Namespace: name.Namespace})
		case 0x80:
			if entry.Directory || attr.Name != "" {
				continue
			}
			if !attr.Resident && attr.FirstVCN != 0 {
				continue
			}
			if entry.Size != nil {
				return listing.Record{}, errors.New("multiple unnamed data attributes")
			}
			size := attr.DataSize
			if attr.Resident {
				size = uint64(len(attr.Value))
			}
			entry.Size = &size
		}
	}
	return entry, nil
}
