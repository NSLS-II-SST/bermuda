package signal

import (
	"fmt"
	"math"
)

// Phase unwrapping in dastard needs sample-to-sample steps well inside half
// the 1 phi0 wrap interval, and the whole signal inside the 16 phi0 range of
// the int16 encoding (2 phi0 kept as headroom).
const (
	bigStepLimit   = 0.88 // phi0, steps in the direction of the larger limit
	smallStepLimit = 0.12 // phi0, steps in the other direction
	rangeLimit     = 14.0 // phi0
)

// UnwrapSafe checks that the largest pulse (maxHeight, phi0) with noise
// noiseSigma and baselines spread over baselineRange stays unwrappable. The
// noise term is 4*sigma*sqrt(2), the difference of two noise samples. For a
// negative sign the up/down step limits are swapped. The error names the
// failed limit ("rise", "fall" or "range") and the numbers involved.
func UnwrapSafe(maxHeight float64, tmpl Template, noiseSigma, baselineRange float64, sign int) error {
	if r := maxHeight + baselineRange/2; !(r < rangeLimit) {
		return fmt.Errorf("unwrap safety: range limit failed: height %g + baseline_range/2 %g = %g phi0, must be < %g", maxHeight, baselineRange/2, r, rangeLimit)
	}
	noise := 4 * noiseSigma * math.Sqrt2
	riseLimit, fallLimit := bigStepLimit, smallStepLimit
	if sign < 0 {
		riseLimit, fallLimit = smallStepLimit, bigStepLimit
	}
	if s := maxHeight*tmpl.MaxRise() + noise; !(s < riseLimit) {
		return fmt.Errorf("unwrap safety: rise limit failed: height %g * max rise %g + noise %g = %g phi0/sample, must be < %g", maxHeight, tmpl.MaxRise(), noise, s, riseLimit)
	}
	if s := maxHeight*tmpl.MaxFall() + noise; !(s < fallLimit) {
		return fmt.Errorf("unwrap safety: fall limit failed: height %g * max fall %g + noise %g = %g phi0/sample, must be < %g", maxHeight, tmpl.MaxFall(), noise, s, fallLimit)
	}
	return nil
}
