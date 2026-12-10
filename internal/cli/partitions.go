package cli

import (
	"encoding/json"
	"errors"
	"fmt"

	"disk-recovery/internal/partition"
	"disk-recovery/internal/storage"

	"github.com/spf13/cobra"
)

func newPartitions() *cobra.Command {
	var image string
	var disk uint32
	var offset, sectorSize int64
	var jsonOutput bool
	cmd := &cobra.Command{
		Use:   "partitions",
		Short: "List partitions or identify an NTFS volume image",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, _ []string) (result error) {
			imageSet := cmd.Flags().Changed("image")
			diskSet := cmd.Flags().Changed("disk")
			if imageSet == diskSet || (imageSet && image == "") {
				return usageError{errors.New("specify exactly one of --image PATH or --disk N")}
			}
			if !imageSet && (cmd.Flags().Changed("offset") || cmd.Flags().Changed("sector-size")) {
				return usageError{errors.New("--offset and --sector-size require --image")}
			}
			if !storage.ValidSectorSize(sectorSize) || offset < 0 || offset%sectorSize != 0 {
				return usageError{errors.New("use a power-of-two sector size from 512 to 65536 and a nonnegative, sector-aligned byte offset")}
			}
			if err := cmd.Context().Err(); err != nil {
				return err
			}
			var src storage.Reader
			var err error
			if imageSet {
				src, err = storage.OpenImage(image, sectorSize)
			} else {
				src, err = storage.OpenDisk(disk)
			}
			if err != nil {
				return err
			}
			defer func() { result = errors.Join(result, src.Close()) }()
			var explicit *int64
			if cmd.Flags().Changed("offset") {
				explicit = &offset
			}
			table, err := partition.Read(cmd.Context(), src, explicit)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if jsonOutput {
				if err := json.NewEncoder(out).Encode(table); err != nil {
					return fmt.Errorf("write partition output: %w", err)
				}
			} else {
				if _, err := fmt.Fprintf(out, "%s (%d-byte logical sectors)\n", table.Scheme, table.SectorSize); err != nil {
					return err
				}
				for _, p := range table.Partitions {
					if _, err := fmt.Fprintf(out, "%d  byte offset %d  size %d bytes  %s  %q\n", p.Number, p.Offset, p.Size, p.Type, p.Name); err != nil {
						return err
					}
				}
			}
			if len(table.Diagnostics) != 0 {
				return partialError{errors.New(table.Diagnostics[0])}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&image, "image", "", "read from a disk or volume image")
	cmd.Flags().Uint32Var(&disk, "disk", 0, "read from a Windows physical disk by number")
	cmd.Flags().Int64Var(&offset, "offset", 0, "identify a standalone NTFS volume at this byte offset in the image")
	cmd.Flags().Int64Var(&sectorSize, "sector-size", storage.DefaultImageSectorSize, "image logical sector size in bytes")
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "emit a JSON partition table")
	return cmd
}
