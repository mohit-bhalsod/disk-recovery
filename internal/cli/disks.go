package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"disk-recovery/internal/storage"

	"github.com/spf13/cobra"
)

func newDisks() *cobra.Command {
	var jsonOutput bool
	cmd := &cobra.Command{
		Use:   "disks",
		Short: "List present Windows physical disks",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			disks, diagnostics, scanErr := storage.Disks(cmd.Context())
			scanErr = errors.Join(scanErr, errors.Join(diagnostics...))
			if scanErr != nil && len(disks) == 0 {
				return fmt.Errorf("disk enumeration failed: %w", scanErr)
			}
			out := cmd.OutOrStdout()
			if jsonOutput {
				if err := json.NewEncoder(out).Encode(disks); err != nil {
					return fmt.Errorf("write disk output: %w", err)
				}
			} else {
				if len(disks) == 0 {
					if _, err := fmt.Fprintln(out, "No physical disks found."); err != nil {
						return err
					}
				}
				for _, disk := range disks {
					if err := writeDisk(out, disk); err != nil {
						return err
					}
				}
			}
			if scanErr != nil {
				return partialError{fmt.Errorf("incomplete disk enumeration: %w", scanErr)}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "emit a JSON array; unknown properties are null")
	return cmd
}

func newDisk() *cobra.Command {
	diskCmd := &cobra.Command{
		Use:   "disk",
		Short: "Inspect Windows disk metadata",
		Args:  noArgs,
		RunE:  showHelp,
	}
	var disk uint32
	info := &cobra.Command{
		Use:   "info --disk N",
		Short: "Show Windows disk properties",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !cmd.Flags().Changed("disk") {
				return usageError{errors.New("specify --disk N")}
			}
			if err := cmd.Context().Err(); err != nil {
				return err
			}
			properties, err := storage.DescribeDisk(disk)
			if err != nil {
				return err
			}
			return writeDisk(cmd.OutOrStdout(), properties)
		},
	}
	info.Flags().Uint32Var(&disk, "disk", 0, "Windows physical disk number")
	diskCmd.AddCommand(info)
	return diskCmd
}

func writeDisk(w io.Writer, info storage.DiskInfo) error {
	_, err := fmt.Fprintf(w, "Disk %d\n  Capacity: %s\n  Logical sector: %s\n  Physical sector: %s\n  Bus: %s\n  Model: %s\n  Serial: %s\n",
		info.Number, byteSize(info.SizeBytes), byteSize(info.LogicalSectorSize), byteSize(info.PhysicalSectorSize),
		knownText(info.BusType), knownText(info.Model), knownText(info.Serial))
	return err
}

func byteSize(size *int64) string {
	if size == nil {
		return "unknown"
	}
	return fmt.Sprintf("%d bytes", *size)
}

func knownText(value *string) string {
	if value == nil || strings.TrimSpace(*value) == "" {
		return "unknown"
	}
	return *value
}
