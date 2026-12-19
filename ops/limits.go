package ops

import "time"

// Limits are gear.yaml's config limits against hostile files (contract/openapi.yaml, info.description).
type Limits struct {
	FileBytes     uint64 `json:"file_bytes"`
	UnpackedBytes uint64 `json:"unpacked_bytes"`
	Parts         int    `json:"parts"`
	Ratio         uint64 `json:"ratio"`
	Pages         int    `json:"pages"`
	Seconds       int    `json:"seconds"`
}

// DefaultLimits are gear.yaml's defaults; file_bytes, unpacked_bytes, parts and ratio are the office Gear's
// (office v0.2.2 gear.yaml config limits), so a file converted here opens there too.
func DefaultLimits() Limits {
	return Limits{FileBytes: 50 << 20, UnpackedBytes: 256 << 20, Parts: 10000, Ratio: 200, Pages: 1000, Seconds: 120}
}

func (l Limits) duration() time.Duration { return time.Duration(l.Seconds) * time.Second }
