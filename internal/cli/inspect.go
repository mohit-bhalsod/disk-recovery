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

func newInspect() *cobra.Command {
	var path string
	var disk uint32
	var sector, offset int64
	var number int
	cmd := &cobra.Command{
		Use: "inspect", Short: "Read NTFS boot geometry as JSON", Args: noArgs,
		RunE: func(cmd *cobra.Command, _ []string) (result error) {
			flags := cmd.Flags()
			image, explicit := flags.Changed("image"), flags.Changed("offset")
			switch {
			case image == flags.Changed("disk") || image && path == "":
				return usageError{errors.New("specify exactly one of --image PATH or --disk N")}
			case !image && (explicit || flags.Changed("sector-size")):
				return usageError{errors.New("--offset and --sector-size require --image")}
			case number < 0 || flags.Changed("partition") && (number == 0 || explicit):
				return usageError{errors.New("--partition requires a positive number and cannot be combined with --offset")}
			case !storage.ValidSectorSize(sector) || offset < 0 || offset%sector != 0:
				return usageError{errors.New("invalid sector size or unaligned byte offset")}
			}
			if err := cmd.Context().Err(); err != nil {
				return err
			}
			var src storage.Reader
			var err error
			if image {
				src, err = storage.OpenImage(path, sector)
			} else {
				src, err = storage.OpenDisk(disk)
			}
			if err != nil {
				return err
			}
			defer func() { result = errors.Join(result, src.Close()) }()
			var at *int64
			if explicit {
				at = &offset
			}
			table, err := partition.Read(cmd.Context(), src, at)
			if err != nil {
				return err
			}
			if number == 0 {
				if len(table.Partitions) != 1 {
					return usageError{errors.New("select a volume with --partition N")}
				}
				number = table.Partitions[0].Number
			}
			for _, p := range table.Partitions {
				if p.Number != number {
					continue
				}
				view, err := storage.NewView(src, p.Offset, p.Size)
				if err != nil {
					return err
				}
				g, err := ntfs.ReadBoot(view)
				if err != nil {
					return fmt.Errorf("partition %d at byte %d: %w", p.Number, p.Offset, err)
				}
				if p.Offset%g.SectorSize != 0 || (table.Scheme != "ntfs" || !image) && src.SectorSize() != g.SectorSize {
					return errors.New("NTFS sector geometry conflicts with source alignment")
				}
				data := struct {
					Partition int   `json:"partition"`
					Offset    int64 `json:"offset_bytes"`
					ntfs.Geometry
				}{p.Number, p.Offset, g}
				if err := json.NewEncoder(cmd.OutOrStdout()).Encode(data); err != nil {
					return err
				}
				if len(table.Diagnostics) != 0 {
					return partialError{errors.New(table.Diagnostics[0])}
				}
				return nil
			}
			return fmt.Errorf("partition %d was not found", number)
		},
	}
	cmd.Flags().StringVar(&path, "image", "", "read from a disk or NTFS image")
	cmd.Flags().Uint32Var(&disk, "disk", 0, "read from a Windows physical disk")
	cmd.Flags().IntVar(&number, "partition", 0, "select a partition number")
	cmd.Flags().Int64Var(&offset, "offset", 0, "byte offset of an NTFS volume in an image")
	cmd.Flags().Int64Var(&sector, "sector-size", storage.DefaultImageSectorSize, "image logical sector size in bytes")
	return cmd
}
