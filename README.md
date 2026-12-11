# Disk Recovery CLI

The CLI reads disk images and Windows physical disks. It can dump sectors, list MBR and GPT partitions, identify an NTFS volume image, and copy a Windows disk to a file on separate verified storage. NTFS file listing and extraction are later milestones.

## Build

Use Go 1.26.0 or later. The initial physical disk target is Windows 11 amd64. Image commands work on other Go platforms and require ordinary file read permission.

```powershell
go build -o recovery.exe ./cmd/recovery
.\recovery.exe --version
.\recovery.exe --help
go vet ./...
go test ./...
```

## Inspect a synthetic image

Run this in PowerShell from a directory where you can create a file. The fixture uses `CreateNew` so an existing file is preserved.

```powershell
$fixtureBytes = [byte[]]::new(1024)
[Text.Encoding]::ASCII.GetBytes('Synthetic second sector').CopyTo($fixtureBytes, 512)
$fixturePath = Join-Path (Get-Location) 'synthetic.img'
$fixture = [IO.File]::Open($fixturePath, [IO.FileMode]::CreateNew, [IO.FileAccess]::Write)
try { $fixture.Write($fixtureBytes, 0, $fixtureBytes.Length) } finally { $fixture.Dispose() }
.\recovery.exe sectors --image $fixturePath --start 1 --count 1
```

`--start` is a zero-based logical sector number. Image sector size defaults to 512 bytes. Use `--sector-size` for another power of two from 512 to 65,536 bytes. The default count is one sector and the maximum is 16. Each sector header shows its absolute byte offset, and the hex rows show offsets within that sector. The command emits readable bytes up to the first failed read and reports the failed and skipped byte ranges on stderr. Ctrl+C stops the operation between reads. A Windows device read already in progress can take time to return.

## Windows disk commands

```powershell
.\recovery.exe disks --json
.\recovery.exe disk info --disk N
.\recovery.exe sectors --disk N --start 0 --count 1
```

Replace `N` with the current disk number from `disks`. Enumeration uses the Windows disk device interface class. Without `--json`, `disks` prints the same fields as `disk info`. JSON represents unknown fields with `null`. Text output displays them as `unknown`. The capacity and logical sector size must be available and consistent for a raw read. Windows can require an Administrator terminal for direct disk access.

Use synthetic fixtures and disposable images for testing. Before running against a real device, get explicit approval and verify a backup or image. All source handles are read-only. Prefer an image made with an established recovery tool for failing media. [Microsoft disk enumeration documentation](https://learn.microsoft.com/en-us/windows/win32/fileio/disk-enumeration)

## List partitions

```powershell
.\recovery.exe partitions --image .\fixture.img --json
.\recovery.exe partitions --image .\prefixed-volume.img --offset 1048576
```

The first command reads a whole-disk image or detects an NTFS volume at its start. The second checks for NTFS at an explicit byte offset. The offset must be aligned to the logical sector size. Use `--sector-size 4096` for a whole-disk image with 4 KiB logical sectors. On Windows, `--disk N` can select a physical disk. Inspecting a physical disk can require elevation.

MBR numbers preserve primary table slots and start logical partitions at 5. GPT numbers preserve entry slots. Byte offsets are relative to the source. GPT headers and entry arrays are checked independently. One valid copy yields a partition list with exit code 3 and a diagnostic identifying the unavailable copy. A hybrid MBR or two inconsistent valid GPT copies produce an error. NTFS recognition checks the boot signature and volume size. File records and volume contents remain unverified. [UEFI GPT specification](https://uefi.org/specs/UEFI/2.11/05_GUID_Partition_Table_Format.html)

## Inspect NTFS boot geometry

```powershell
.\recovery.exe inspect --image .\fixture.img --partition 1
```

The command emits JSON with the volume offset, sector and cluster sizes, MFT record size, and starting clusters of the MFT and its mirror. For an embedded standalone NTFS volume, use `--offset` with its byte offset. Use `--offset 0` for a standalone image whose primary boot signature is damaged. The backup is accepted only if its geometry confirms its location at the end of the bounded volume. Backup use yields exit code 3. [NTFS boot-sector layout](https://github.com/torvalds/linux/blob/master/fs/ntfs3/ntfs.h)

```powershell
.\recovery.exe mft --image .\fixture.img --partition 1 --record 5
```

`mft` reports a single record's header, names, and attribute metadata as JSON. It reports an unresolved attribute list in this raw record view with exit code 3. The MFT reader can bootstrap from a record 0 attribute list when each extension that supplies another extent is reachable through the mapping established so far. Circular or unreachable layouts are rejected.

## List active NTFS files

```powershell
.\recovery.exe ls --image .\fixture.img --partition 1
```

`ls` emits JSON with active base records, their names and reconstructed paths, and the logical size of each unnamed data stream when available. It reads fragmented MFTs, follows supported attribute-list references, and uses the MFT mirror to bootstrap record 0 if necessary. Names with unverified parents have a diagnostic and omit the path. Unsupported layouts and unreadable records appear in the scan summary, subject to its diagnostic limit. These conditions, unresolved paths, scan limits, and mirror use yield exit code 3. A listing describes metadata and does not establish that file contents are readable.

### Tree, search, and export

```powershell
.\recovery.exe tree --image .\fixture.img --partition 1
.\recovery.exe search --image .\fixture.img --partition 1 --name "*.jpg"
.\recovery.exe export --image .\fixture.img --partition 1 --format csv
.\recovery.exe export --image .\fixture.img --partition 1 --format csv --output E:\files.csv
```

`tree` renders paths as indented text. `search` applies a case-sensitive Go glob to the original filename and emits the matching rows with the volume scan summary. `export` supports CSV and JSON on standard output or, on Windows, a new file at an absolute local drive-letter path with `--output`. Direct export rejects existing files and destination reparse points. For a physical source, it also verifies that the destination volume is on separate storage. JSON includes the scan summary. CSV contains one row per name, with apostrophes prefixed to text that a spreadsheet could interpret as a formula. Partial scan diagnostics go to stderr.

## Recover one file

```powershell
.\recovery.exe recover --image .\fixture.img --partition 1 --record 42 --sequence 3 --output E:\recovered-file.bin
```

Use the record ID and sequence shown by `ls` or `mft`. The Windows command supports resident and ordinary nonresident data, including fragmented and sparse streams. It rejects stale references, reserved records, directories, compressed or encrypted files, reparse points, and alternate data streams.

Recovery writes and syncs a temporary file in the destination directory, then publishes it under the requested name without replacing an existing file. The adjacent `<output>.recovery.jsonl` manifest records the source, original names, expected and copied byte counts, SHA-256 on successful copying, and the outcome. A read error stops recovery, records the unreadable logical range, and triggers cleanup of the temporary file. A crash can leave a `.partial` file or a manifest with only a `started` entry. [Windows file rename semantics](https://learn.microsoft.com/en-us/windows-hardware/drivers/ddi/ntifs/ns-ntifs-_file_rename_information)

### Recover a directory

```powershell
.\recovery.exe recover-dir --image .\fixture.img --partition 1 --record 42 --sequence 3 --output E:\Recovered
```

Choose an active directory record and specify a new destination directory. Recovery follows validated parent record references, skips DOS-only aliases and reserved records, and rejects directory reparse points and cycles. Names use a record-number and name-index prefix to avoid collisions and preserve the original file name in the per-file manifest. The destination root contains `directory.recovery.json` with scan counts and a summary. Individual failures produce partial status while other entries can still be recovered.

## Image a Windows disk

```powershell
.\recovery.exe image --disk N --output E:\usb.img
```

Use the current disk number from `disks` and an absolute drive-letter path in an existing directory on another physical disk. Both `usb.img` and `usb.img.map.jsonl` are created exclusively. The command checks that Windows can resolve the destination volume's disk extents, compares them with the open source disk, and checks available space for the image plus initial map data. Ambiguous disk backing, reparse points, and existing files cause the command to fail. The map can grow as errors accumulate. An out-of-space or write error ends the operation with an incomplete result. [Windows volume disk extents](https://learn.microsoft.com/en-us/windows-hardware/drivers/ddi/ntddvol/ni-ntddvol-ioctl_volume_get_volume_disk_extents)

Imaging reads sequentially in chunks of up to 1 MiB. On a read error it works through the affected chunk in logical sector units, with up to three attempts per sector after the initial chunk read. The default aborts on the first persistent unreadable range and retains the readable prefix. With `--salvage`, it logs each gap and fills only that range with zeros. A completed salvage with gaps returns 3. Ctrl+C stops between reads and leaves an incomplete image. Use an established recovery imager for failing media.

The sidecar is JSON Lines. Its `header` contains the source disk number, image path, expected byte count, logical sector size, and salvage setting. Each `unreadable` record gives the offset, length, error, and intended action. The final `summary` gives the actual written and zero-filled byte counts and a status of `complete`, `partial`, or `incomplete`. Treat an image as incomplete if the process failed or the sidecar has no final summary. Exit code 0 and a `complete` summary indicate that every source byte was read and the image synced.

## Exit status

| Code | Meaning |
| --- | --- |
| 0 | Complete success |
| 1 | Operation failed |
| 2 | Invalid command usage |
| 3 | Partial result with diagnostics on stderr |

The source reader API exposes `ReadAt`, `Close`, size, and logical sector size. Bounded views borrow an open source and expose an independent range with its own byte offsets. The caller keeps the source open for the lifetime of its views and closes it afterward. Tests use synthetic images and simulated reads.

## Parser hardening

The test suite replays malformed boot sectors, mapping pairs, FILE records, attribute lists, and partition tables. To mutate the seeds or measure the synthetic read and path-reconstruction workloads, run:

```powershell
go test ./internal/filesystem/ntfs '-run=^$' '-fuzz=^FuzzMappingPairs$' '-fuzztime=30s'
go test ./internal/partition '-run=^$' '-fuzz=^FuzzPartitionTable$' '-fuzztime=30s'
go test ./internal/filesystem/ntfs ./internal/listing '-run=^$' '-bench=Benchmark' -benchmem
```

The fragmented-stream benchmark uses a synthetic memory-backed device. It measures parser and stream overhead without measuring disk throughput. The listing benchmark reconstructs paths for 100,000 records.

To compare partition extents with [The Sleuth Kit's `mmls`](https://www.sleuthkit.org/sleuthkit/man/mmls.html), set `RECOVERY_TEST_MMLS` to its absolute executable path and run `go test ./internal/partition -run TestSleuthKitPartitionExtents -v`. This creates disposable MBR/EBR and GPT fixture files. A separate NTFS comparison uses [the public `ntfs-lastaccess.raw` sample](https://github.com/msuhanov/ntfs-samples#ntfs-lastaccessraw), whose NTFS partition starts at sector 128. Compare the listing of `/test/1.txt` with `fls` and the recovered bytes with `icat` using the same image and offset.

On Windows, run the repeatable NTFS comparison with:

```powershell
$env:RECOVERY_TEST_NTFS_SAMPLE = 'C:\Fixtures\ntfs-lastaccess.raw'
$env:RECOVERY_TEST_TSK_BIN = 'C:\Tools\sleuthkit\bin'
go test ./internal/cli -run TestSleuthKitNTFSRecovery -v
```

The test verifies the 256 MiB sample by SHA-256 and passes only a temporary copy to Sleuth Kit. Additional checks with Sleuth Kit 4.15.0 matched all 1,140 bytes of `/2.txt` in `ntfs-ptrn.raw` and confirmed that recovery rejects the compressed `/1.txt` in `ntfs-ramslack.raw`. The CLI listed `ntfs-2m.raw` with 2 MiB clusters. Sleuth Kit 4.15.0 rejected that sample's cluster-size encoding, so the result has no Sleuth Kit comparison. [Public NTFS test images](https://github.com/msuhanov/ntfs-samples)

When a valid MFT allocation bitmap covers the scan, listings and directory recovery inspect allocated records only. If a present bitmap is invalid or unreadable, the scanner falls back to examining all slots and reports a partial result.
