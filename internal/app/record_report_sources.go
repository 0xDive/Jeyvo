package app

import (
	"os"
	"strings"
)

// SourceDiagnostics intentionally exports no filesystem paths, HLS addresses,
// init data, decoder output or hashes. It explains why postprocessing refuses
// a part without adding the potentially multi-gigabyte video to the ZIP.
func recordSourceDiagnostics(rec Record) []map[string]any {
	// Include protected rescue originals even after a successful remux.
	// Neither checkpoint contents nor private paths are exported.
	type rowPart struct {
		part Part
		role string
	}
	parts := make([]rowPart, 0, len(rec.Files)+len(rec.SourceFiles))
	seen := make(map[string]bool)
	for _, entry := range []struct {
		data []Part
		role string
	}{{rec.Files, "current"}, {rec.SourceFiles, "source"}} {
		for _, part := range entry.data {
			if part.Path == "" || seen[part.Path] {
				continue
			}
			seen[part.Path] = true
			parts = append(parts, rowPart{part, entry.role})
			if len(parts) >= 256 {
				break
			}
		}
		if len(parts) >= 256 {
			break
		}
	}
	out := make([]map[string]any, 0, len(parts))
	for i, entry := range parts {
		part := entry.part
		pending := strings.HasSuffix(part.Path, ".part")
		row := map[string]any{
			"index":              i + 1,
			"role":               entry.role,
			"protected_original": entry.role == "source" && strings.HasSuffix(part.Path, ".part"),
			"format":             captureSourceExtension(part.Path),
			"pending":            pending,
			"registered_bytes":   part.Bytes,
		}
		st, err := os.Lstat(part.Path)
		if err != nil || !st.Mode().IsRegular() {
			row["file_state"] = "missing_or_not_regular"
			out = append(out, row)
			continue
		}
		row["file_state"] = "present"
		row["actual_bytes"] = st.Size()
		cp, err := loadSegmentCheckpoint(part.Path)
		if os.IsNotExist(err) {
			row["checkpoint_state"] = "absent"
		} else if err != nil {
			row["checkpoint_state"] = "invalid"
		} else {
			row["checkpoint_version"] = cp.Version
			row["committed_bytes"] = cp.Bytes
			row["checkpoint_state"] = "metadata_valid"
			if cp.Version == 2 && cp.Bytes <= st.Size() {
				if f, e := os.Open(part.Path); e == nil {
					if e = validateCheckpointTail(f, cp); e == nil {
						row["checkpoint_state"] = "tail_digest_verified"
					} else {
						row["checkpoint_state"] = "tail_digest_mismatch"
					}
					_ = f.Close()
				} else {
					row["checkpoint_state"] = "unreadable"
				}
			} else if cp.Bytes > st.Size() {
				row["checkpoint_state"] = "beyond_file_size"
			}
		}
		out = append(out, row)
	}
	return out
}
