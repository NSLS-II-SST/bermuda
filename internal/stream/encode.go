// Package stream encodes channel samples and packs them into dastard
// Resonator UDP packets.
package stream

import "math"

// EncodePhase returns phi (in phi0) as dastard's wrapped 16-bit phase: 65536
// counts per phi0, two's-complement wraparound.
func EncodePhase(phi float64) int16 {
	return int16(uint16(int64(math.Round(phi*65536)) & 0xffff))
}

// EncodeRaw returns phi as a raw (non-wrapping) value with 4096 counts per
// phi0, clamped to the int16 range.
func EncodeRaw(phi float64) int16 {
	v := math.Round(phi * 4096)
	return int16(math.Max(math.MinInt16, math.Min(math.MaxInt16, v)))
}
