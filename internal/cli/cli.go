package cli

import (
	"context"
	"errors"
	"fmt"
	"io"

	"disk-recovery/internal/imaging"
	"disk-recovery/internal/storage"

	"github.com/spf13/cobra"
)

const (
	exitSuccess = 0
	exitFailure = 1
	exitUsage   = 2
	exitPartial = 3
	version     = "0.1.0"
)

type usageError struct{ error }
type partialError struct{ error }

func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	root := newRoot()
	if args == nil {
		args = []string{}
	}
	root.SetArgs(args)
	root.SetOut(stdout)
	root.SetErr(stderr)
	cmd, err := root.ExecuteContextC(ctx)
	if err == nil {
		return exitSuccess
	}

	code := exitFailure
	var usage usageError
	var partial partialError
	switch {
	case errors.As(err, &usage):
		code = exitUsage
	case errors.As(err, &partial):
		code = exitPartial
	}
	fmt.Fprintln(stderr, err)
	if code == exitUsage && cmd != nil {
		fmt.Fprintf(stderr, "Run %s --help for usage.\n", cmd.CommandPath())
	}
	return code
}

func newRoot() *cobra.Command {
	root := &cobra.Command{
		Use:           "recovery",
		Short:         "Explore disk images and Windows disks read-only",
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          noArgs,
		RunE:          showHelp,
	}
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return usageError{err}
	})
	root.CompletionOptions.DisableDefaultCmd = true
	root.SetHelpCommand(&cobra.Command{
		Use:   "help [command]",
		Short: "Help about any command",
		RunE: func(_ *cobra.Command, args []string) error {
			target, remaining, err := root.Find(args)
			if err != nil {
				return usageError{err}
			}
			if err := noArgs(target, remaining); err != nil {
				return err
			}
			target.InitDefaultHelpFlag()
			target.InitDefaultVersionFlag()
			return target.Help()
		},
	})
	root.AddCommand(newDisks(), newDisk(), newSectors(), newPartitions(), newInspect(), newMFT(), newLS(), newTree(), newSearch(), newExport(), newRecover(), newRecoverDir(), newImage(storage.OpenDisk, imaging.OpenDestination))
	return root
}

func showHelp(cmd *cobra.Command, _ []string) error { return cmd.Help() }

func noArgs(_ *cobra.Command, args []string) error {
	if len(args) > 0 {
		return usageError{fmt.Errorf("unexpected argument %q", args[0])}
	}
	return nil
}
