package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"

	"disk-recovery/internal/filesystem/ntfs"
	"disk-recovery/internal/imaging"
	"disk-recovery/internal/listing"
	"disk-recovery/internal/partition"
	"disk-recovery/internal/recovery"
	"disk-recovery/internal/storage"

	"github.com/spf13/cobra"
)

type directoryRef struct {
	id       uint64
	sequence uint16
}

type recoveryChild struct {
	ref       directoryRef
	directory bool
	name      string
	ordinal   int
}

type directoryResult struct {
	Source      string   `json:"source"`
	Directory   uint64   `json:"directory_record"`
	Sequence    uint16   `json:"sequence"`
	Output      string   `json:"output_path"`
	Status      string   `json:"status"`
	Scanned     uint64   `json:"scanned_records"`
	Total       uint64   `json:"total_records"`
	Skipped     uint64   `json:"skipped_records"`
	Copied      int      `json:"copied_files"`
	Failed      int      `json:"failed_entries"`
	Limited     bool     `json:"traversal_limited"`
	BitmapError bool     `json:"allocation_bitmap_error,omitempty"`
	Details     []string `json:"diagnostics,omitempty"`
}

func newRecoverDir() *cobra.Command {
	var root directoryRef
	var output string
	cmd := newSourceVolumeCommand("recover-dir", "Recover a selected NTFS directory to a new Windows directory",
		func(cmd *cobra.Command, src storage.Reader, p partition.Partition, volume *storage.View, g ntfs.Geometry) error {
			mft, err := ntfs.OpenMFT(volume, g)
			if err != nil {
				return err
			}
			if err := mft.CheckDirectory(root.id, root.sequence); err != nil {
				return err
			}
			children, result, err := scanRecoveryChildren(cmd.Context(), mft)
			if err != nil {
				return err
			}
			image, _ := cmd.Flags().GetString("image")
			disk, _ := cmd.Flags().GetUint32("disk")
			source := image
			if cmd.Flags().Changed("disk") {
				source = fmt.Sprintf("PhysicalDrive%d", disk)
			}
			result.Source, result.Directory, result.Sequence, result.Output = source, root.id, root.sequence, output
			reader := directoryRecovery{mft: mft, children: children, result: &result, source: source, offset: p.Offset}
			err = imaging.WithRecoveryDirectory(src, output, func(dest imaging.RecoveryDirectory) error {
				walkErr := reader.walk(cmd.Context(), root, dest, output, make(map[directoryRef]bool))
				result.Status = "complete"
				if walkErr != nil || result.Scanned != result.Total || result.Skipped != 0 || result.Failed != 0 || result.Limited || result.BitmapError || mft.UsedMirror || g.UsedBackup {
					result.Status = "partial"
				}
				return errors.Join(walkErr, dest.WriteSummary(func(w io.Writer) error {
					return json.NewEncoder(w).Encode(result)
				}))
			})
			if errors.Is(err, imaging.ErrDestinationPath) {
				return usageError{err}
			}
			if err != nil {
				return err
			}
			if err := json.NewEncoder(cmd.OutOrStdout()).Encode(result); err != nil {
				return err
			}
			if result.Status != "complete" {
				return partialError{errors.New("directory recovery produced partial results")}
			}
			return nil
		})
	cmd.Flags().Uint64Var(&root.id, "record", 0, "directory record number")
	cmd.Flags().Uint16Var(&root.sequence, "sequence", 0, "directory record sequence number")
	cmd.Flags().StringVar(&output, "output", "", "new directory at an absolute Windows drive-letter path")
	cmd.Args = func(cmd *cobra.Command, args []string) error {
		if err := noArgs(cmd, args); err != nil {
			return err
		}
		if !cmd.Flags().Changed("record") || root.sequence == 0 || output == "" {
			return usageError{errors.New("specify --record N, --sequence N, and --output PATH")}
		}
		return nil
	}
	return cmd
}

func scanRecoveryChildren(ctx context.Context, mft *ntfs.MFT) (map[directoryRef][]recoveryChild, directoryResult, error) {
	children := make(map[directoryRef][]recoveryChild)
	result := directoryResult{Total: mft.Count()}
	limit := min(mft.Count(), uint64(listing.MaxRecords))
	bitmap, err := mft.AllocationPrefix(limit)
	if err != nil {
		result.BitmapError = true
		result.Details = append(result.Details, fmt.Sprintf("MFT allocation bitmap: %v; scanning all slots", err))
	}
	var indexed, bytes int
	for result.Scanned < limit && indexed < 250000 && bytes < 32<<20 {
		if err := ctx.Err(); err != nil {
			return nil, result, err
		}
		id := result.Scanned
		result.Scanned++
		if !ntfs.RecordAllocated(bitmap, id) || id < 16 && id != 5 {
			continue
		}
		record, err := mft.ReadResolvedRecord(id)
		if err == nil && (record.Flags&1 == 0 || record.Base != 0) {
			continue
		}
		var metadata listing.Record
		if err == nil {
			metadata, err = listingRecord(id, record)
		}
		if err != nil {
			result.Skipped++
			if len(result.Details) < 16 {
				result.Details = append(result.Details, fmt.Sprintf("record %d: %v", id, err))
			}
			continue
		}
		for i, name := range metadata.Names {
			if name.Namespace == 2 || id == 5 {
				continue
			}
			parent := directoryRef{name.ParentID, name.ParentSequence}
			children[parent] = append(children[parent], recoveryChild{directoryRef{id, metadata.Sequence}, metadata.Directory, name.Value, i})
			indexed++
			bytes += len(name.Value) + 64
		}
	}
	return children, result, nil
}

type directoryRecovery struct {
	mft      *ntfs.MFT
	children map[directoryRef][]recoveryChild
	result   *directoryResult
	source   string
	offset   int64
	attempts int
}

func (r *directoryRecovery) walk(ctx context.Context, ref directoryRef, dest imaging.RecoveryDirectory, output string, ancestors map[directoryRef]bool) error {
	ancestors[ref] = true
	defer delete(ancestors, ref)
	for _, child := range r.children[ref] {
		if r.attempts >= 250000 {
			r.result.Limited = true
			return nil
		}
		r.attempts++
		if err := ctx.Err(); err != nil {
			return err
		}
		name := recovery.DirectoryName(child.name, child.ref.id, child.ordinal)
		path := filepath.Join(output, name)
		var err error
		if child.directory {
			switch {
			case ancestors[child.ref] || len(ancestors) >= 128:
				err = errors.New("directory cycle or depth limit")
			default:
				err = r.mft.CheckDirectory(child.ref.id, child.ref.sequence)
				if err == nil {
					err = dest.Child(name, func(dir imaging.RecoveryDirectory) error {
						return r.walk(ctx, child.ref, dir, path, ancestors)
					})
				}
			}
		} else {
			err = r.copy(ctx, dest, child, name, path)
			if err == nil {
				r.result.Copied++
			}
		}
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			r.result.Failed++
			if len(r.result.Details) < 16 {
				r.result.Details = append(r.result.Details, fmt.Sprintf("record %d: %v", child.ref.id, err))
			}
		}
	}
	return nil
}

func (r *directoryRecovery) copy(ctx context.Context, dest imaging.RecoveryDirectory, child recoveryChild, name, path string) error {
	data, err := r.mft.OpenFile(child.ref.id, child.ref.sequence)
	openErr := err
	var copied recovery.Result
	return dest.WriteFile(name, func(w io.Writer) error {
		if openErr != nil {
			return openErr
		}
		var err error
		copied, err = recovery.Copy(ctx, data.Reader, data.Size, w)
		return err
	}, func(w io.Writer, status string, failure error) error {
		entry := struct {
			Source       string                `json:"source"`
			VolumeOffset int64                 `json:"volume_offset_bytes"`
			Record       uint64                `json:"record_id"`
			Sequence     uint16                `json:"sequence"`
			Name         string                `json:"original_name"`
			Path         string                `json:"output_path"`
			Size         int64                 `json:"expected_bytes"`
			Status       string                `json:"status"`
			Error        string                `json:"error,omitempty"`
			Unreadable   *recovery.ReadFailure `json:"unreadable_range,omitempty"`
			recovery.Result
		}{Source: r.source, VolumeOffset: r.offset, Record: child.ref.id, Sequence: child.ref.sequence,
			Name: child.name, Path: path, Size: data.Size, Status: status, Result: copied}
		if failure != nil {
			entry.Error = failure.Error()
			errors.As(failure, &entry.Unreadable)
		}
		return json.NewEncoder(w).Encode(entry)
	})
}
