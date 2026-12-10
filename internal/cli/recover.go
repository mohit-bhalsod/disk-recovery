package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"disk-recovery/internal/filesystem/ntfs"
	"disk-recovery/internal/imaging"
	"disk-recovery/internal/partition"
	"disk-recovery/internal/recovery"
	"disk-recovery/internal/storage"

	"github.com/spf13/cobra"
)

func newRecover() *cobra.Command {
	var id uint64
	var sequence uint16
	var output string
	cmd := newSourceVolumeCommand("recover", "Recover one NTFS file by record number and sequence",
		func(cmd *cobra.Command, src storage.Reader, p partition.Partition, volume *storage.View, g ntfs.Geometry) error {
			mft, err := ntfs.OpenMFT(volume, g)
			if err != nil {
				return err
			}
			data, err := mft.OpenFile(id, sequence)
			if err != nil {
				return fmt.Errorf("recover record %d: %w", id, err)
			}
			report := struct {
				Partition  int                   `json:"partition"`
				Offset     int64                 `json:"volume_offset_bytes"`
				Image      string                `json:"source_image,omitempty"`
				Disk       *uint32               `json:"source_disk,omitempty"`
				Record     uint64                `json:"record_id"`
				Sequence   uint16                `json:"sequence"`
				Names      []string              `json:"original_names"`
				Output     string                `json:"output_path"`
				Expected   int64                 `json:"expected_bytes"`
				Status     string                `json:"status"`
				MFTMirror  bool                  `json:"used_mft_mirror"`
				Unreadable *recovery.ReadFailure `json:"unreadable_range,omitempty"`
				Error      string                `json:"error,omitempty"`
				recovery.Result
			}{Partition: p.Number, Offset: p.Offset, Record: id, Sequence: sequence, Names: data.Names,
				Output: output, Expected: data.Size, MFTMirror: mft.UsedMirror}
			report.Image, _ = cmd.Flags().GetString("image")
			if cmd.Flags().Changed("disk") {
				number, _ := cmd.Flags().GetUint32("disk")
				report.Disk = &number
			}
			err = imaging.WriteRecovery(src, output, func(dest io.Writer) error {
				var copyErr error
				report.Result, copyErr = recovery.Copy(cmd.Context(), data.Reader, data.Size, dest)
				return copyErr
			}, func(manifest io.Writer, status string, failure error) error {
				report.Status = status
				if failure != nil {
					report.Error = failure.Error()
					errors.As(failure, &report.Unreadable)
				}
				return json.NewEncoder(manifest).Encode(report)
			})
			if errors.Is(err, imaging.ErrDestinationPath) {
				return usageError{err}
			}
			if err != nil {
				return fmt.Errorf("recovery did not complete cleanly after copying %d of %d bytes: %w", report.Written, data.Size, err)
			}
			if err := json.NewEncoder(cmd.OutOrStdout()).Encode(report); err != nil {
				return fmt.Errorf("write recovery result for completed file %q: %w", output, err)
			}
			if mft.UsedMirror {
				return partialError{errors.New("file recovered using an MFT bootstrapped from the mirror")}
			}
			return nil
		})
	cmd.Flags().Uint64Var(&id, "record", 0, "active NTFS file record number")
	cmd.Flags().Uint16Var(&sequence, "sequence", 0, "sequence number from ls or mft")
	cmd.Flags().StringVar(&output, "output", "", "new file at an absolute Windows drive-letter path")
	cmd.Args = func(cmd *cobra.Command, args []string) error {
		if err := noArgs(cmd, args); err != nil {
			return err
		}
		if !cmd.Flags().Changed("record") || sequence == 0 || output == "" {
			return usageError{errors.New("specify --record N, --sequence N, and --output PATH")}
		}
		return nil
	}
	return cmd
}
