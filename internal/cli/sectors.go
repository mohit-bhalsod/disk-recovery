package cli

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"

	"disk-recovery/internal/service"
	"disk-recovery/internal/storage"

	"github.com/spf13/cobra"
)

func newSectors() *cobra.Command {
	var image string
	var disk uint32
	var start, count, sectorSize int64
	cmd := &cobra.Command{
		Use:   "sectors",
		Short: "Dump a bounded range of sectors as hex and ASCII",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, _ []string) (result error) {
			imageSet := cmd.Flags().Changed("image")
			if imageSet == cmd.Flags().Changed("disk") {
				return usageError{errors.New("specify exactly one of --image or --disk")}
			}
			if start < 0 || count < 1 || count > service.MaxSectorCount {
				return usageError{fmt.Errorf("--start must be nonnegative and --count must be from 1 to %d", service.MaxSectorCount)}
			}
			if cmd.Flags().Changed("sector-size") && !imageSet {
				return usageError{errors.New("--sector-size requires --image")}
			}
			if imageSet && image == "" {
				return usageError{errors.New("--image requires a path")}
			}
			if imageSet && !storage.ValidSectorSize(sectorSize) {
				return usageError{fmt.Errorf("--sector-size must be a power of two from 512 to %d bytes", storage.MaxSectorSize)}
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
			defer func() {
				if err := src.Close(); err != nil {
					result = errors.Join(result, fmt.Errorf("close source: %w", err))
				}
			}()

			out := cmd.OutOrStdout()
			n, err := service.ReadSectors(cmd.Context(), src, start, count, func(offset int64, data []byte) error {
				_, err := fmt.Fprintf(out, "Sector %d (byte offset 0x%x)\n%s", offset/src.SectorSize(), offset, hex.Dump(data))
				return err
			})
			var readError *service.SectorReadError
			switch {
			case errors.Is(err, service.ErrSectorRange):
				return usageError{err}
			case n > 0 && (errors.As(err, &readError) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)):
				return partialError{fmt.Errorf("partial sector dump (%d bytes emitted): %w", n, err)}
			default:
				return err
			}
		},
	}
	cmd.Flags().StringVar(&image, "image", "", "read from a regular image file")
	cmd.Flags().Uint32Var(&disk, "disk", 0, "read from a Windows physical disk by number")
	cmd.Flags().Int64Var(&start, "start", 0, "starting logical sector (zero-based)")
	cmd.Flags().Int64Var(&count, "count", 1, fmt.Sprintf("logical sectors to read (maximum %d)", service.MaxSectorCount))
	cmd.Flags().Int64Var(&sectorSize, "sector-size", storage.DefaultImageSectorSize, "image logical sector size in bytes")
	return cmd
}
