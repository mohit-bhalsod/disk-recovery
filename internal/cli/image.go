package cli

import (
	"errors"
	"fmt"

	"disk-recovery/internal/imaging"
	"disk-recovery/internal/storage"

	"github.com/spf13/cobra"
)

func newImage(
	openDisk func(uint32) (storage.Reader, error),
	openDestination func(storage.PhysicalReader, uint32, string) (imaging.File, imaging.File, error),
) *cobra.Command {
	var disk uint32
	var output string
	var salvage bool
	cmd := &cobra.Command{
		Use:   "image --disk N --output PATH",
		Short: "Copy a physical disk to a new image on a separate verified disk",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, _ []string) (result error) {
			if !cmd.Flags().Changed("disk") || output == "" {
				return usageError{errors.New("specify --disk N and --output PATH")}
			}
			if err := cmd.Context().Err(); err != nil {
				return err
			}
			src, err := openDisk(disk)
			if err != nil {
				return err
			}
			defer func() { result = errors.Join(result, src.Close()) }()
			physical, ok := src.(storage.PhysicalReader)
			if !ok {
				return errors.New("source does not expose a verifiable physical disk identity")
			}
			image, mapFile, err := openDestination(physical, disk, output)
			if errors.Is(err, imaging.ErrDestinationPath) {
				return usageError{err}
			}
			if err != nil {
				return err
			}
			var last int64
			summary, copyErr := imaging.Copy(cmd.Context(), physical, image, mapFile, imaging.Options{
				SourceDisk: disk, OutputPath: output, Salvage: salvage,
				Progress: func(written, total int64) {
					if written == total || written-last >= 1<<30 {
						fmt.Fprintf(cmd.ErrOrStderr(), "Wrote %d of %d image bytes\n", written, total)
						last = written
					}
				},
			})
			if err := errors.Join(copyErr, image.Close(), mapFile.Close()); err != nil {
				return fmt.Errorf("imaging incomplete (%d of %d bytes written): %w", summary.Written, physical.Size(), err)
			}
			if summary.ZeroFilled != 0 {
				return partialError{fmt.Errorf("image contains %d zero-filled unreadable bytes; see %q", summary.ZeroFilled, imaging.MapPath(output))}
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Wrote %d bytes to %q\n", summary.Written, output)
			return err
		},
	}
	cmd.Flags().Uint32Var(&disk, "disk", 0, "Windows physical disk number")
	cmd.Flags().StringVar(&output, "output", "", "absolute drive-letter path for a new image")
	cmd.Flags().BoolVar(&salvage, "salvage", false, "zero-fill unreadable bytes and record them in the sidecar")
	return cmd
}
