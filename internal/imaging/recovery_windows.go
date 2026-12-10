package imaging

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"unsafe"

	"disk-recovery/internal/storage"

	"golang.org/x/sys/windows"
)

// WriteRecovery journals the attempt and publishes only a synced payload.
func WriteRecovery(src storage.Reader, path string, copyFile func(io.Writer) error, journal func(io.Writer, string, error) error) error {
	return withOutputParent(src, path, func(parent windows.Handle, name string) error {
		return writeRecoveryAt(parent, name, copyFile, journal)
	})
}

type recoveryDirectory windows.Handle

func WithRecoveryDirectory(src storage.Reader, path string, use func(RecoveryDirectory) error) error {
	return withOutputParent(src, path, func(parent windows.Handle, name string) error {
		return recoveryDirectory(parent).Child(name, use)
	})
}

func (dir recoveryDirectory) Child(name string, use func(RecoveryDirectory) error) error {
	handle, err := openRelative(windows.Handle(dir), name, directoryAccess, directoryShare, windows.FILE_CREATE, windows.FILE_DIRECTORY_FILE)
	if err != nil {
		return fmt.Errorf("create recovery directory %q: %w", name, err)
	}
	defer windows.CloseHandle(handle)
	return use(recoveryDirectory(handle))
}

func (dir recoveryDirectory) WriteFile(name string, copyFile func(io.Writer) error, journal func(io.Writer, string, error) error) error {
	return writeRecoveryAt(windows.Handle(dir), name, copyFile, journal)
}

func (dir recoveryDirectory) WriteSummary(write func(io.Writer) error) error {
	const name = "directory.recovery.json"
	return writeReportAt(windows.Handle(dir), name, name, write)
}

func writeRecoveryAt(parent windows.Handle, name string, copyFile func(io.Writer) error, journal func(io.Writer, string, error) error) (result error) {
	manifestName := name + ".recovery.jsonl"
	if !validComponent(manifestName) {
		return fmt.Errorf("%w: recovery manifest filename is too long", ErrDestinationPath)
	}
	const options = windows.FILE_NON_DIRECTORY_FILE | windows.FILE_SEQUENTIAL_ONLY
	h, err := openRelative(parent, manifestName, windows.FILE_GENERIC_WRITE, 0, windows.FILE_CREATE, options)
	if err != nil {
		return fmt.Errorf("create recovery manifest: %w", err)
	}
	manifest := os.NewFile(uintptr(h), manifestName)
	defer func() { result = errors.Join(result, manifest.Close()) }()
	if err := journal(manifest, "started", nil); err != nil {
		return fmt.Errorf("write recovery manifest: %w", err)
	}
	if err := manifest.Sync(); err != nil {
		return fmt.Errorf("sync recovery manifest: %w", err)
	}
	err = publishRecovery(parent, name, copyFile)
	status := "complete"
	if err != nil {
		status = "incomplete"
	}
	if logErr := journal(manifest, status, err); logErr != nil {
		return errors.Join(err, fmt.Errorf("write recovery outcome: %w", logErr))
	}
	return errors.Join(err, manifest.Sync())
}

func publishRecovery(parent windows.Handle, name string, copyFile func(io.Writer) error) (result error) {
	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		return err
	}
	tempName := ".recovery-" + hex.EncodeToString(token[:]) + ".partial"
	h, err := openRelative(parent, tempName, windows.FILE_GENERIC_WRITE|windows.DELETE, 0, windows.FILE_CREATE,
		windows.FILE_NON_DIRECTORY_FILE|windows.FILE_SEQUENTIAL_ONLY)
	if err != nil {
		return fmt.Errorf("create temporary recovery file: %w", err)
	}
	file := os.NewFile(uintptr(h), tempName)
	published := false
	defer func() {
		if !published {
			remove := byte(1)
			if cleanup := windows.SetFileInformationByHandle(h, windows.FileDispositionInfo, &remove, 1); cleanup != nil {
				result = errors.Join(result, fmt.Errorf("remove temporary file %q: %w", tempName, cleanup))
			}
		}
		result = errors.Join(result, file.Close())
	}()
	if err := copyFile(file); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return fmt.Errorf("sync recovered file: %w", err)
	}
	if err := renameRecovery(h, name); err != nil {
		return fmt.Errorf("publish recovered file %q: %w", name, err)
	}
	published = true
	return nil
}

func renameRecovery(file windows.Handle, name string) error {
	if !validComponent(name) {
		return ErrDestinationPath
	}
	units, err := windows.UTF16FromString(name)
	if err != nil {
		return err
	}
	// A simple name and a null RootDirectory rename within the same parent.
	// ReplaceIfExists stays zero to preserve existing files and links.
	info := struct {
		ReplaceIfExists uint32
		RootDirectory   windows.Handle
		FileNameLength  uint32
		FileName        [256]uint16
	}{FileNameLength: uint32(2 * (len(units) - 1))}
	copy(info.FileName[:], units)
	var status windows.IO_STATUS_BLOCK
	return windows.NtSetInformationFile(file, &status, (*byte)(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), windows.FileRenameInformation)
}
