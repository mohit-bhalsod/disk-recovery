# Disk recovery safety rules

- Open source devices and images read-only. Never request write access, lock or dismount volumes, change disk attributes, run repairs, or write filesystem metadata.
- Never write output to the source physical disk, even on a different partition. Resolve source identity and destination volume disk extents before allowing output. Fail closed if a physical source or destination cannot be resolved. Reject aliases of input images and avoid overwriting existing output by default.
- Use synthetic fixtures and disposable images first. Automated tests must never access physical drives. Real-device tests require explicit human approval and a verified backup or image.
- Validate lengths, offsets, arithmetic, allocation sizes, run counts, and record references from untrusted inputs. Bound memory, scan sizes, and retries. Support cancellation. Malformed input must produce explicit errors or diagnostics without panics or silent substitution.
- Report unreadable ranges, incomplete scans, unsupported features, and partial recovery explicitly. Require data verification before claiming successful recovery.
- Never follow destination symlinks or reparse points. Reject traversal, absolute recovered paths, Windows reserved names, and alternate-stream syntax. Resolve collisions deterministically and record original names in a manifest.

Implement the milestones in PLAN.md in order. Phase 1 ends at user review.
