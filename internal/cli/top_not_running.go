package cli

import (
	"encoding/json"
	"strconv"
)

// MarshalJSON leaves the byte fields out of a row with no measured container
// (ADR 0037): zero would read as a measurement. The shallower fields below
// take precedence over the embedded row's fields of the same name.
func (r topRow) MarshalJSON() ([]byte, error) {
	type row topRow
	if !r.unmeasured {
		return json.Marshal(row(r))
	}
	return json.Marshal(struct {
		row
		TotalBytes    *uint64 `json:"totalBytes,omitempty"`
		AnonBytes     *uint64 `json:"anonBytes,omitempty"`
		CacheBytes    *uint64 `json:"fileCacheBytes,omitempty"`
		ShmemBytes    *uint64 `json:"shmemBytes,omitempty"`
		KernelBytes   *uint64 `json:"kernelBytes,omitempty"`
		ResidualBytes *uint64 `json:"residualBytes,omitempty"`
	}{row: row(r)})
}

// totalCell is the TOTAL column: "not running" when nothing was measured.
func (r topRow) totalCell() string {
	if r.unmeasured {
		return "not running"
	}
	return compact(r.TotalBytes)
}

func (r topRow) bytesCell(bytes uint64) string {
	if r.unmeasured {
		return "-"
	}
	return compact(bytes)
}

// csvBytes is empty for a row with nothing measured.
func (r topRow) csvBytes(bytes uint64) string {
	if r.unmeasured {
		return ""
	}
	return strconv.FormatUint(bytes, 10)
}

func byteSort(field string) bool {
	switch field {
	case "name", "namespace", "diagnosis":
		return false
	default:
		return true
	}
}
