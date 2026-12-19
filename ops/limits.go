package ops

import "time"

// Limits are the configuration's limits against hostile files (contract/openapi.yaml, info.description; gear.yaml
// config limits).
type Limits struct {
	FileBytes     int64 `json:"file_bytes"`
	UnpackedBytes int64 `json:"unpacked_bytes"`
	Parts         int   `json:"parts"`
	Ratio         int64 `json:"ratio"`
	Pages         int   `json:"pages"`
	Seconds       int   `json:"seconds"`
}

// DefaultLimits are the defaults of gear.yaml config limits; file_bytes, unpacked_bytes, parts and ratio are the
// office Gear's (its gear.yaml config limits), so a file this Gear converts opens there too.
func DefaultLimits() Limits {
	return Limits{FileBytes: 50 << 20, UnpackedBytes: 256 << 20, Parts: 10000, Ratio: 200, Pages: 1000, Seconds: 120}
}

func (l Limits) duration() time.Duration { return time.Duration(l.Seconds) * time.Second }
