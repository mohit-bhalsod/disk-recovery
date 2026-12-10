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
	return newVolumeCommand("inspect", "Read NTFS boot geometry as JSON",
		func(cmd *cobra.Command, p partition.Partition, _ *storage.View, g ntfs.Geometry) error {
			data := struct {
				Partition int   `json:"partition"`
				Offset    int64 `json:"offset_bytes"`
				ntfs.Geometry
			}{p.Number, p.Offset, g}
			return json.NewEncoder(cmd.OutOrStdout()).Encode(data)
		})
}

func newVolumeCommand(name, description string, run func(*cobra.Command, partition.Partition, *storage.View, ntfs.Geometry) error) *cobra.Command {
	return newSourceVolumeCommand(name, description, func(cmd *cobra.Command, _ storage.Reader, p partition.Partition, view *storage.View, g ntfs.Geometry) error {
		return run(cmd, p, view, g)
	})
}

func newSourceVolumeCommand(name, description string, run func(*cobra.Command, storage.Reader, partition.Partition, *storage.View, ntfs.Geometry) error) *cobra.Command {
	var path string
	var disk uint32
	var sector, offset int64
	var number int
	cmd := &cobra.Command{
		Use: name, Short: description, Args: noArgs,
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
			var table partition.Table
			if explicit {
				if offset >= src.Size() {
					return usageError{errors.New("--offset is outside the image")}
				}
				table.Scheme = "ntfs"
				table.Partitions = []partition.Partition{{Number: 1, Offset: offset, Size: src.Size() - offset, Type: "NTFS"}}
			} else {
				table, err = partition.Read(cmd.Context(), src, nil)
				if err != nil {
					return err
				}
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
				size := p.Size
				if table.Scheme == "ntfs" {
					size = src.Size() - p.Offset
				}
				view, err := storage.NewView(src, p.Offset, size)
				if err != nil {
					return err
				}
				g, err := ntfs.ReadBootWithFallback(view, src.SectorSize())
				if err != nil {
					return fmt.Errorf("partition %d at byte %d: %w", p.Number, p.Offset, err)
				}
				if p.Offset%g.SectorSize != 0 || (table.Scheme != "ntfs" || !image) && src.SectorSize() != g.SectorSize {
					return errors.New("NTFS sector geometry conflicts with source alignment")
				}
				var diagnostics error
				for _, message := range table.Diagnostics {
					diagnostics = errors.Join(diagnostics, errors.New(message))
				}
				if g.UsedBackup {
					diagnostics = errors.Join(diagnostics, errors.New("using the validated NTFS backup boot sector"))
				}
				if err := run(cmd, src, p, view, g); err != nil {
					return errors.Join(err, diagnostics)
				}
				if diagnostics != nil {
					return partialError{diagnostics}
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
