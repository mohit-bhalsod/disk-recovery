# USB Diagnostics and Data Recovery — Real-World Use Case

## 1. Background

The project originated from a real-world issue with an NTFS-formatted USB flash drive. Windows initially allowed reading existing files but prevented creating directories, copying new files or modifying existing data.

Troubleshooting required multiple Windows utilities, registry checks, PowerShell commands and third-party recovery software.

The objective is to consolidate these diagnostic operations into a single CLI application that automatically identifies storage problems, explains their likely causes and recommends safe recovery options.

## 2. Affected device

| Property | Value |
|---|---|
| Manufacturer | iBall |
| Device name | Generic Flash Disk |
| Device type | USB flash drive |
| Filesystem | NTFS |
| Operating system | Windows 11 |
| Drive letter | D: |
| Volume label | Mohit |
| Physical write-protection switch | Not present |
| Initial read access | Available |
| Initial write access | Blocked |
| Storage capacity | Not established |

## 3. Initial symptoms

- Existing files could initially be accessed.
- Creating new files or directories failed.
- Copying files to the USB drive failed.
- Windows displayed "The disk is write-protected."
- Formatting was not acceptable because the existing data was important.

## 4. Troubleshooting performed

### 4.1 Disk-level write protection

Commands executed:

```cmd
diskpart
list disk
select disk N
attributes disk
```

Observed result:

```text
Current Read-only State : Yes
```

Attempted to clear the attribute:

```cmd
attributes disk clear readonly
```

Response:

```text
Disk attributes cleared successfully.
```

However, checking the attributes again still returned:

```text
Current Read-only State : Yes
```

**Finding:** Successfully clearing the configurable read-only attribute does not necessarily mean that the effective read-only state has been cleared.

The application must distinguish between software-configured read-only attributes and effective device write protection.

### 4.2 Windows registry restrictions

Commands executed:

```cmd
reg query "HKLM\SOFTWARE\Policies\Microsoft\Windows\RemovableStorageDevices" /s
```

```cmd
reg query "HKLM\SYSTEM\CurrentControlSet\Control\StorageDevicePolicies"
```

Both returned:

```text
ERROR: The system was unable to find the specified registry key or value.
```

**Finding:** No write-protection restrictions were found in the inspected registry locations.

Missing registry keys should be treated as unconfigured settings, not diagnostic failures.

The application should additionally inspect applicable user-level policies and other relevant storage restrictions.

### 4.3 Windows Group Policy

The following policies were inspected:

```text
Computer Configuration
  Administrative Templates
    System
      Removable Storage Access
```

Policies checked:

- Removable Disks: Deny write access
- All Removable Storage classes: Deny all access

Both were Not Configured.

**Finding:** The inspected Group Policy settings were not responsible for the write protection.

### 4.4 PowerShell disk diagnostics

Command executed:

```powershell
Get-Disk | Format-Table Number, FriendlyName, SerialNumber, OperationalStatus, IsReadOnly, IsOffline, HealthStatus, Size -AutoSize
```

Initial result:

```text
IsReadOnly : True
```

Attempted to clear the read-only state:

```powershell
Set-Disk -Number N -IsReadOnly $false
```

Subsequent result:

```text
Number FriendlyName       IsReadOnly OperationalStatus HealthStatus
------ ------------       ---------- ----------------- ------------
1      Generic Flash Disk False      Online            Healthy
```

**Finding:** Windows subsequently reported the disk as writable, online and healthy.

However, this did not establish that the filesystem was healthy or that physical write operations would succeed.

### 4.5 Filesystem write test

Command executed:

```powershell
New-Item -Path "D:\USB_TEST" -ItemType Directory
```

Result:

```text
New-Item : The file or directory is corrupted and unreadable.

CategoryInfo : WriteError
FullyQualifiedErrorId : CreateDirectoryIOError,Microsoft.PowerShell.Commands.NewItemCommand
```

**Finding:** Although the disk-level read-only state was cleared, filesystem operations still failed.

The reported error changed from write protection to filesystem corruption.

### 4.6 NTFS filesystem diagnostics

Command executed in read-only mode:

```cmd
chkdsk D:
```

Important output:

```text
The type of the file system is NTFS.
Shadow copying the specified volume is not supported.

Volume label is Mohit.

WARNING! /F parameter not specified.
Running CHKDSK in read-only mode.

Read-only chkdsk found bad on-disk uppercase table - using system table.

Stage 1: Examining basic file system structure ...
768 file records processed.
File verification completed.
2 large file records processed.
0 bad file records processed.

Stage 2: Examining file name linkage ...
Error detected in index $SII for file 9.
Error detected in index $SII for file 9.
Error detected in index $SII for file 9.
16 reparse records processed.
812 index entries processed.
Index verification completed.

Errors found. CHKDSK cannot continue in read-only mode.
```

**Confirmed NTFS problems:**

- Corrupted `$UpCase` metadata.
- Errors in the `$SII` security descriptor index belonging to `$Secure`, MFT record number 9.
- Filesystem consistency errors requiring further investigation.

**Encouraging findings:**

- CHKDSK processed 768 file records.
- No bad file records were reported during Stage 1.
- Some NTFS metadata remained readable.

These findings do not guarantee that all file contents are recoverable.

CHKDSK repair was deliberately deferred to avoid modifying the original filesystem before recovering the data.

### 4.7 Conventional file backup failure

Attempted backup:

```cmd
robocopy D:\ E:\USB_bk /E /COPY:DAT /DCOPY:DAT /R:0 /W:0 /XJ /XD "System Volume Information" "$RECYCLE.BIN" /TEE /LOG:E:\USB_bk.log
```

Result:

```text
ERROR 1392 (0x00000570)
The file or directory is corrupted and unreadable.
```

**Finding:** Standard Windows filesystem APIs could not reliably access or enumerate the corrupted filesystem.

Alternative commands considered:

```cmd
dir D:\ /a /s
```

```powershell
Get-ChildItem -LiteralPath "D:\" -Recurse -Force -File
```

These commands also depend on the Windows filesystem driver and therefore may encounter the same corruption.

Their successful execution was not established.

### 4.8 Third-party data recovery software

DMDE was evaluated as an alternative to conventional filesystem access.

Its relevant capabilities include:

- Raw physical disk access.
- Direct NTFS metadata parsing.
- Browsing corrupted filesystems.
- Displaying filenames and file sizes.
- Reconstructing directory structures.
- Recovering files to another storage device.

DMDE was considered useful, but its free recovery capabilities are limited.

This motivated the development of a custom Go-based recovery application.

Complete recovery of the affected USB drive has not yet been established.

## 5. Root cause assessment

| Possible issue | Assessment |
|---|---|
| Configurable disk read-only attribute | Initially present or suspected; later reported cleared |
| Registry-based write protection | Not found in inspected locations |
| Group Policy restrictions | Not configured |
| Physical write-protection switch | Not present |
| NTFS `$UpCase` corruption | Confirmed by CHKDSK |
| NTFS `$Secure` / `$SII` corruption | Confirmed by CHKDSK |
| NTFS filesystem access failure | Confirmed |
| NAND flash memory failure | Possible, not confirmed |
| USB controller failure | Possible, not confirmed |
| Permanent hardware write protection | Not established |
| Individual file content corruption | Unknown |

The application must clearly distinguish confirmed problems, suspected problems and untested conditions.

A disk reporting Healthy through Windows storage APIs does not guarantee that its physical media or filesystem is healthy.

## 6. Feature requirements

### 6.1 Automatic disk diagnostics

Implement a single diagnostic command:

```powershell
recovery diagnose --disk 1
```

The command should automatically collect:

- Physical disk number.
- Device name and manufacturer.
- Serial number, when available.
- Storage capacity.
- Bus type.
- Logical and physical sector sizes.
- Partition information.
- Filesystem type.
- Volume labels and drive letters.
- Disk online/offline status.
- Configured read-only attributes.
- Effective write-protection status, when obtainable.
- Volume-level read-only attributes.
- Available hardware health information.
- Raw sector readability.

Prefer native Windows APIs over parsing command-line output wherever practical.

### 6.2 Write-protection analyzer

Implement a dedicated diagnostic module capable of inspecting:

- Disk-level attributes.
- Volume-level attributes.
- Windows registry restrictions.
- Applicable Group Policy settings.
- Device-reported write protection.
- Differences between configured and effective read-only states.

Relevant Windows APIs and control codes:

- `IOCTL_DISK_GET_DISK_ATTRIBUTES`
- `IOCTL_DISK_IS_WRITABLE`
- `IOCTL_STORAGE_QUERY_PROPERTY`
- `IOCTL_DISK_GET_DRIVE_GEOMETRY_EX`
- `IOCTL_DISK_GET_LENGTH_INFO`
- `IOCTL_DISK_GET_DRIVE_LAYOUT_EX`
- `IOCTL_VOLUME_GET_VOLUME_DISK_EXTENTS`

Do not automatically clear read-only attributes.

A successful attribute change must not be interpreted as proof of successful physical writes.

### 6.3 Filesystem integrity analyzer

Implement native, read-only NTFS integrity checks.

Inspect:

- NTFS boot sector.
- Backup boot sector.
- `$MFT`.
- `$MFTMirr`.
- MFT record signatures.
- Update Sequence Arrays.
- `$FILE_NAME` attributes.
- `$DATA` attributes.
- `$ATTRIBUTE_LIST`.
- Data runs.
- `$Bitmap`.
- `$UpCase`.
- `$Secure`.
- `$SII` and `$SDH` indexes.
- Directory indexes.
- Invalid parent references.
- Invalid cluster references.
- Truncated or malformed attributes.

The parser should continue inspecting independent structures when another structure is corrupted.

For example, corrupted security descriptor indexes should not automatically prevent listing filenames from readable MFT records.

Initial integrity checks do not need to replicate the entire CHKDSK implementation.

### 6.4 Raw filesystem explorer

Implement file enumeration without relying on the Windows filesystem driver.

Read MFT records directly and extract:

- Filename.
- File extension.
- Logical file size.
- Allocated file size.
- MFT record number.
- Parent directory reference.
- Creation timestamp.
- Modification timestamp.
- Directory/file flag.
- Deleted/in-use flag.
- Resident/non-resident data status.
- Compression and encryption flags.
- Metadata integrity status.

Reconstruct directory trees using valid parent references.

Handle orphaned files, invalid references, duplicate filenames and directory cycles.

Support CSV and JSON exports.

### 6.5 Error classification

Translate operating system errors into meaningful diagnostic categories.

| Error | Code | Classification |
|---|---|---|
| ERROR_WRITE_PROTECT | 19 | Write protection |
| ERROR_ACCESS_DENIED | 5 | Access or permission restriction |
| ERROR_NOT_READY | 21 | Device unavailable |
| ERROR_CRC | 23 | Data integrity/read error |
| ERROR_SECTOR_NOT_FOUND | 27 | Sector access failure |
| ERROR_READ_FAULT | 30 | Device read failure |
| ERROR_IO_DEVICE | 1117 | Device I/O failure |
| ERROR_FILE_CORRUPT | 1392 | File or directory corruption |
| ERROR_DISK_CORRUPT | 1393 | Filesystem corruption |

Preserve the original operating system error code alongside the human-readable explanation.

Do not assume that an individual error code conclusively identifies the physical root cause.

### 6.6 Disk imaging

Support creating sector-by-sector images before attempting extensive recovery operations.

Example:

```powershell
recovery image --disk 1 --output E:\usb.img
```

Requirements:

- Read-only source access.
- Configurable block size.
- Bounded retry count.
- Progress reporting.
- Cancellation support.
- Resume support.
- Unreadable sector tracking.
- Read error logging.
- Image integrity verification.
- Persistent map of unreadable regions.
- Prevention of writing the image onto the source physical disk.

If unreadable regions are represented using zero-filled bytes, explicitly record them in the imaging map. Never silently treat missing data as successfully recovered data.

### 6.7 File recovery

Recover file contents directly from NTFS metadata and data runs.

Example:

```powershell
recovery recover --image E:\usb.img --output E:\USB_bk
```

Requirements:

- Resident file recovery.
- Non-resident file recovery.
- Fragmented file recovery.
- Sparse file handling.
- Recursive directory recovery.
- File recovery progress.
- Safe filename sanitization.
- Destination collision handling.
- Recovery error reports.
- Partial recovery identification.
- Protection against directory traversal and unsafe output paths.

Unsupported compressed, encrypted or otherwise complex files must be reported explicitly rather than silently producing invalid files.

## 7. Proposed CLI commands

```powershell
# List physical storage devices
recovery disks

# Run automatic diagnostics
recovery diagnose --disk 1

# Inspect write protection
recovery diagnose --disk 1 --check write-protection

# Inspect NTFS integrity
recovery diagnose --disk 1 --check filesystem

# Inspect an existing disk image
recovery diagnose --image E:\usb.img

# Export diagnostic results
recovery diagnose --disk 1 --json E:\diagnostics.json

# Create a raw disk image
recovery image --disk 1 --output E:\usb.img

# List files from an image
recovery ls --image E:\usb.img --partition 1

# Display directory tree
recovery tree --image E:\usb.img --partition 1

# Export filenames and sizes
recovery export --image E:\usb.img --format csv --output E:\files.csv

# Recover files
recovery recover --image E:\usb.img --partition 1 --output E:\USB_bk
```

These are proposed command interfaces. Adapt them to the existing CLI architecture.

## 8. Diagnostic report example

The following illustrates the desired output based on the observed troubleshooting results:

```text
DISK DIAGNOSTIC REPORT
============================================

Device: Generic Flash Disk
Manufacturer: iBall
Disk number: 1
Bus type: USB
Volume: D:
Filesystem: NTFS

DEVICE STATUS
--------------------------------------------
Online                     PASS
Read-only attribute        CLEARED
Effective write access     NOT VERIFIED
Windows health status      HEALTHY
Physical media health      UNKNOWN

WINDOWS RESTRICTIONS
--------------------------------------------
Registry write protection  NOT FOUND
Group Policy restriction   NOT CONFIGURED
Physical lock switch       ABSENT

FILESYSTEM INTEGRITY
--------------------------------------------
MFT file records           PARTIALLY VERIFIED
Bad file records           0 REPORTED
UpCase metadata            CORRUPTED
Secure SII index           CORRUPTED
Directory creation         FAILED
Windows filesystem access  FAILED

ERRORS
--------------------------------------------
1392: File or directory is corrupted
      and unreadable.

ASSESSMENT
--------------------------------------------
Confirmed NTFS metadata corruption.
Physical media failure cannot be ruled out.

RECOMMENDED ACTIONS
--------------------------------------------
1. Avoid modifying the source disk.
2. Create a sector-by-sector disk image.
3. Inspect readable MFT records.
4. Export filenames and sizes.
5. Recover files to a separate disk.
6. Verify recovered data before repair.
```

## 9. Diagnostic result model

Create structured diagnostic results that can later be consumed by both the CLI and GUI.

Suggested statuses:

- PASS
- FAIL
- WARNING
- UNKNOWN
- NOT_APPLICABLE
- SKIPPED

Each diagnostic result should include:

- Unique diagnostic identifier.
- Diagnostic category.
- Status.
- Severity.
- Human-readable message.
- Technical details.
- Original error code.
- Evidence collected.
- Recommended action.
- Whether the action modifies the source.
- Diagnostic duration.

Keep the diagnostic engine independent of terminal formatting.

## 10. Mandatory safety requirements

- Never open source disks with write permissions.
- Never automatically clear disk or volume attributes.
- Never automatically modify registry settings.
- Never automatically modify Group Policy.
- Never run CHKDSK with `/f` or `/r`.
- Never format a disk.
- Never modify partition tables.
- Never modify NTFS metadata.
- Never recover files onto the source physical disk.
- Never automatically perform filesystem write tests.
- Never interpret unavailable health information as healthy hardware.
- Never silently ignore unreadable sectors.
- Validate all offsets, sizes and binary structures.
- Prevent integer overflow and excessive memory allocation.
- Use bounded retries on failing devices.
- Prefer working with disk images.
- Test using synthetic images and disposable virtual disks.
- Do not access physical disks during automated tests.

The initial application is strictly a diagnostic and recovery utility, not a filesystem repair utility.

## 11. Testing requirements

Create test fixtures for:

1. Healthy NTFS filesystem.
2. Corrupted NTFS boot sector.
3. Invalid MFT record signature.
4. Invalid Update Sequence Array.
5. Corrupted `$UpCase` metadata.
6. Corrupted `$Secure` / `$SII` index.
7. Invalid directory references.
8. Corrupted data runs.
9. Truncated disk images.
10. Simulated unreadable sectors.
11. Read-only storage devices.
12. Fragmented files.
13. Sparse files.
14. Malformed binary structures.
15. Cyclic directory references.

Use mocked storage readers and Windows API adapters to test hardware error conditions without requiring physical devices.

Add fuzz tests for binary parsers.

## 12. Implementation priorities

### Phase A — Device diagnostics

- Disk enumeration.
- Windows storage API integration.
- Disk and volume attributes.
- Registry inspection.
- Error classification.
- Structured diagnostic reporting.

### Phase B — Safe disk imaging

- Raw disk reads.
- Image creation.
- Progress reporting.
- Error maps.
- Resume support.

### Phase C — NTFS integrity diagnostics

- Boot sector parsing.
- MFT parsing.
- Metadata validation.
- Corruption detection.
- Graceful handling of damaged structures.

### Phase D — File exploration

- Filename and size extraction.
- Directory reconstruction.
- Search.
- CSV and JSON exports.

### Phase E — Data recovery

- File extraction.
- Fragmented file support.
- Partial recovery reporting.
- Recovery verification.

### Future — Desktop GUI

Expose the existing diagnostic and recovery services through a desktop interface without rewriting the underlying engine.

## 13. Instructions for Codex

Read the existing PLAN.md and AGENTS.md before implementing these requirements.

Treat this document as a supplementary real-world use case and feature specification.

Integrate the diagnostic features into the existing architecture instead of creating a separate application.

Implement one phase at a time.

Prefer native Windows APIs and custom Go filesystem parsers. Avoid unnecessary external dependencies and existing NTFS parser libraries for the core implementation.

Write tests alongside implementation, document unsupported features and preserve the read-only safety guarantees throughout development.
