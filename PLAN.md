# Disk Recovery CLI — implementation plan for Codex

## Objective
Build a Windows-first, read-only disk exploration and NTFS recovery CLI in Go. Implement the on-disk parser from scratch for learning and control. The initial practical goal is to list filenames, logical sizes and paths from a corrupted NTFS USB drive even when Windows Explorer and Robocopy fail. Later recover readable files to another physical disk. GUI is explicitly deferred; keep the engine reusable for a future Wails/React/TypeScript frontend.

## Context and constraints
The motivating USB drive is an iBall device. Windows previously reported write protection, then reported IsReadOnly=False after attribute changes. Directory creation and Robocopy failed with error 1392. Read-only CHKDSK reported a bad uppercase table and errors in `$Secure` index `$SII` (record 9), but no bad file records in its first stage. This does not prove all MFT records or file contents are intact. The parser should not depend on `$Secure` or `$UpCase` for basic enumeration. Do not attempt to repair this drive. Prefer an image made with an established recovery tool before experimenting on real hardware.

## Non-negotiable safety rules
- Open all source devices and images read-only; never request GENERIC_WRITE, lock/dismount volumes, change disk attributes, invoke repair commands, or write filesystem metadata.
- Never write output to the source physical disk, including another partition on it. Resolve destination volume disk extents and source identity; fail closed when identity cannot be established for physical sources. Reject output aliases of input images, and do not overwrite existing output by default.
- Use synthetic fixtures and disposable images first. No automated tests may access physical drives. Real-device tests require explicit human approval and a verified backup/image.
- Validate all untrusted lengths, offsets, arithmetic, allocation sizes, run counts and record references. Bound memory, scan sizes and retry counts; support cancellation. Malformed data must never panic or silently become valid data.
- Report unreadable ranges, incomplete scans, unsupported features and partial recovery explicitly. Never claim successful recovery based solely on metadata.
- Never follow destination symlinks/reparse points or permit path traversal, absolute recovered paths, Windows reserved names or alternate-stream syntax in output names. Resolve collisions deterministically and record original names in a manifest.

## Stack and architecture
- Go (current locally installed supported version; record minimum version in go.mod), Windows 11 amd64 initially.
- Cobra CLI, golang.org/x/sys/windows, standard library encoding/binary, io, encoding/csv, encoding/json, log/slog, testing.
- No database, GUI, network services or existing NTFS parser dependency in core. Reference implementations may be used as test oracles.
- CLI -> application services -> NTFS/partition parsers -> bounded read-only storage abstraction. No CLI printing inside parsers. Use context cancellation in long operations; progress via callbacks/events; typed errors and structured diagnostics.

Suggested layout:
```text
cmd/recovery/main.go
internal/cli/
internal/storage/       # image, Windows raw device, bounded reader
internal/partition/     # MBR, GPT
internal/filesystem/ntfs/ # boot, MFT, fixup, attributes, runs, tree
internal/service/       # orchestration
internal/recovery/      # safe extraction and manifests
internal/export/        # CSV, JSON
internal/testfixture/   # deterministic fixture builders
testdata/              # small fixtures only
docs/                  # architecture, formats, limitations
 README.md
 AGENTS.md
```

Storage contract (adapt if needed, document changes):
```go
type Reader interface {
    io.ReaderAt
    io.Closer
    Size() int64
    SectorSize() int64
}
```
Use bounded partition views and checked arithmetic. Image sector size defaults to 512 only as an explicit documented assumption; allow override. Windows raw reads must respect device logical sector alignment (use aligned bounce reads for arbitrary ReaderAt requests), handle short reads, and serialize seek/read if using a shared file pointer. Distinguish logical and physical sector sizes. Use build tags and a clear unsupported-platform error for physical access outside Windows; image parsing should remain portable.

## CLI contract (proposed)
Use `--image PATH` or `--disk N` as mutually exclusive source flags. Partition selection is explicit where ambiguous. Support `--offset` for standalone volume images where appropriate. All commands have help, useful exit codes and diagnostics on stderr; machine-readable stdout must remain clean.
```powershell
recovery disks --json
recovery disk info --disk 1
recovery sectors --image fixture.img --start 0 --count 1
recovery partitions --image fixture.img
recovery inspect --image fixture.img --partition 1
recovery mft --image fixture.img --partition 1 --record 5
recovery ls --image fixture.img --partition 1 --recursive --format csv
recovery tree --image fixture.img --partition 1
recovery search --image fixture.img --partition 1 --name "*.jpg"
recovery export --image fixture.img --partition 1 --format csv --output E:\files.csv
recovery image --disk 1 --output E:\usb.img
recovery recover --image E:\usb.img --partition 1 --record 42 --output E:\USB_bk
```
These are target interfaces, not existing commands. Do not implement placeholder commands that report fake success. Exit codes: 0 complete success, 1 failure, 2 invalid usage, 3 partial result (document consistently).

## Phase 1 — read-only storage and CLI (implement first)
1. Inspect local repository and Go environment; initialize module only if absent. Use module name `disk-recovery` for a new local project unless a real repository path is known.
2. Scaffold Cobra root, version/help, error handling and storage interfaces. Implement image reader and bounded reader with tests for EOF, invalid offsets, short reads and overflow.
3. Enumerate Windows disk interfaces via SetupAPI or documented storage APIs, not assumptions about contiguous disk numbers. Query device number, capacity, bus type, model, logical/physical sector size and optional serial. Unknown properties must be labeled unknown. Avoid parsing localized command output.
4. Open `\\.\PhysicalDriveN` using CreateFile with GENERIC_READ, OPEN_EXISTING and appropriate sharing; use DeviceIoControl for geometry/length/properties. Close handles on all paths. Implement aligned raw reads. Clearly report access denied and administrator requirement; do not auto-elevate.
5. Implement `disks`, `disk info`, `sectors` (bounded hex/ASCII output). Image-backed commands must work without elevation. Limit default sector count and enforce a documented maximum.
6. Add README with build/run instructions, examples using fixtures, safety limitations and Windows prerequisites.
Acceptance: gofmt, go vet, go test ./..., Windows amd64 build; fixture bytes match expected hex output; no physical write-capable handles anywhere. Report actual test results, not assumed results. Stop at this milestone for user review before Phase 2.

## Phase 2 — partitions and imaging
- Parse MBR signature, four entries, protective MBR and bounded EBR chains (cycle detection); parse GPT headers and entry arrays with CRC32 checks, bounds and backup-header fallback. Reject invalid overlaps or report them explicitly; never silently trust corrupt tables.
- Recognize standalone NTFS volume images and partition offsets. Validate sector units and disk bounds.
- Implement sequential raw imaging with bounded chunks, progress, cancellation, limited retries and a sidecar map of unreadable ranges. Default abort on unreadable data; explicit salvage mode may zero-fill gaps only with a manifest and partial exit status. No silent zero fill. Verify destination capacity and physical separation; write to new files only. Do not position this prototype as a replacement for mature failing-media imagers.
Acceptance: synthetic MBR/GPT/EBR fixtures, invalid CRC, cyclic EBR, truncated image, read-error injection and image byte comparison tests.

## Phase 3 — NTFS parser
- Parse boot sector OEM ID, bytes/sector, sectors/cluster, total sectors, MFT/MFTMirr LCN and signed record-size encoding. Validate all geometry and offsets. Support backup boot sector only when location/geometry can be validated.
- Bootstrap MFT record 0, apply update sequence array fixups (verify sector trailers before replacement), parse its unnamed `$DATA` runs, then read MFT through its logical stream rather than assuming contiguous records. MFTMirr fallback is limited to mirrored records, not a full MFT copy.
- Parse FILE headers, in-use/directory flags, sequence numbers, base references, resident/nonresident attributes, `$STANDARD_INFORMATION`, `$FILE_NAME`, `$DATA`, `$ATTRIBUTE_LIST`. Resolve extension records with bounded recursion, sequence validation and cycle detection; explicitly report unsupported layouts until implemented.
- Decode mapping pairs: variable-length unsigned run lengths, signed relative LCN deltas, sparse runs, VCN continuity, overflow and volume bounds. Respect logical/allocated/initialized sizes. Do not expose uninitialized disk bytes as file content.
- Preserve UTF-16 names, namespace and hard links; report malformed names. Basic enumeration must work without security indexes or uppercase table. Do not pretend host Unicode case folding equals NTFS collation.
Acceptance: unit tests for fixups, signed sizes, resident data, fragmented/sparse runs, truncated attributes, invalid record references; fuzz binary parsers with bounded resources.

## Phase 4 — file listing (first practical recovery milestone)
- Enumerate valid MFT records, initially active files only. Reconstruct hierarchy using `$FILE_NAME` parent references, sequence numbers and root record 5. Handle multiple names/hard links, orphan records, cycles, stale parents and corrupted records; expose orphan bucket and diagnostics rather than invent paths.
- Report record ID, sequence, original name, reconstructed path, logical unnamed data size in bytes, timestamps, directory flag, allocation status and metadata confidence. Do not equate metadata confidence with readable contents.
- Implement ls/tree/search/export; stream or bound memory for large volumes; CSV/JSON output with schema documentation and safe handling of spreadsheet formula injection. List partial results with explicit scan summary.
Acceptance: known fixture tree and sizes match expected values; fixture with damaged `$UpCase`/`$Secure` still lists intact MFT records; malformed records do not prevent scanning subsequent records when safe.

## Phase 5 — file recovery
- Extract resident data and ordinary nonresident streams, including fragmented and sparse files; zero-fill sparse/uninitialized logical ranges according to NTFS semantics, not unreadable sectors.
- Resolve attribute lists before claiming complete extraction. Initially reject compressed, encrypted/EFS and unsupported reparse/alternate stream layouts with clear diagnostics; do not silently recover incorrect bytes. Never follow reparse points.
- Recover by record ID and sequence; later support selected directory trees. Sanitize paths, preserve original names in manifest, prevent overwrites and destination escape. Write temporary output, verify byte counts, optionally SHA-256, then finalize; label incomplete files explicitly.
- Manifest: source identity, record ID, original and output path, expected/written bytes, hash if available, unreadable ranges, status and errors. Continue safely on individual failures with partial exit status.
Acceptance: byte-for-byte fixture recovery for resident, fragmented and sparse data; tests for malicious paths, collisions, short reads, cancellation, unsupported attributes and destination-on-source rejection.

## Phase 6 — hardening and future scope
- Add corruption corpus, fuzz tests, large-image benchmarks, bounded caching and profiling. Compare outputs against established tools on disposable images. Document unsupported features and known risks.
- Future only: deleted files, file carving, lost partitions, compressed streams, FAT32/exFAT, Linux physical devices, GUI via Wails. Filesystem repair is not part of this read-only project.

## Reference material
Use these for understanding and independent validation, not wholesale copying. Check licenses before reusing code.
- https://flatcap.github.io/linux-ntfs/ntfs/
- https://github.com/libyal/libfsntfs
- https://github.com/Velocidex/go-ntfs
- https://github.com/sleuthkit/sleuthkit
- https://learn.microsoft.com/en-us/windows/win32/api/fileapi/nf-fileapi-createfilew
- https://learn.microsoft.com/en-us/windows/win32/api/ioapiset/nf-ioapiset-deviceiocontrol

## Instructions for Codex
Start with Phase 1 only. Inspect existing files before editing, preserve user changes, and create AGENTS.md with the safety rules above. Explain implementation decisions briefly, keep dependencies minimal, write tests alongside code, and update README. Run formatting, tests and builds available in the local environment; distinguish cross-compilation from actual Windows runtime validation. Never run against the user's real USB or execute destructive commands. At the end, summarize files changed, commands to run, test results, remaining limitations and next milestone. Ask for review before moving to Phase 2.
