# Disk Recovery CLI

Phase 1 provides read-only sector inspection of disk images and Windows physical disks. Partition parsing, NTFS file listing, imaging, and extraction are later milestones.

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

## Exit status

| Code | Meaning |
| --- | --- |
| 0 | Complete success |
| 1 | Operation failed |
| 2 | Invalid command usage |
| 3 | Partial result with diagnostics on stderr |

The source reader API exposes `ReadAt`, `Close`, size, and logical sector size. Bounded views borrow an open source and expose an independent range with its own byte offsets. The caller keeps the source open for the lifetime of its views and closes it afterward. Tests use synthetic images and simulated reads.
