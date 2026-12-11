// Package signal generates the raw per-channel TES signal (phi0) of the
// simulator: pulse template, Poisson pulse arrivals with pile-up, noise.
package signal

import (
	"fmt"
	"math"
)

// Template is the unit pulse shape, sampled at the channel sample rate.
// The peak is exactly 1 and the tail is truncated once it falls below 1e-4.
type Template struct {
	Samples []float64
}

const tailCut = 1e-4

// NewTemplate samples exp(-t/fall) - exp(-t/rise), normalised to peak 1.
// It panics unless 0 < riseS < fallS and rateHz > 0 (callers pass validated
// configuration; this guards against silent NaNs).
func NewTemplate(riseS, fallS, rateHz float64) Template {
	if !(riseS > 0) || !(fallS > 0) || !(riseS < fallS) || !(rateHz > 0) {
		panic(fmt.Sprintf("signal: NewTemplate needs 0 < riseS < fallS and rateHz > 0, got rise=%g fall=%g rate=%g", riseS, fallS, rateHz))
	}
	f := func(t float64) float64 { return math.Exp(-t/fallS) - math.Exp(-t/riseS) }
	tPeak := math.Log(fallS/riseS) * riseS * fallS / (fallS - riseS)
	analytic := f(tPeak)
	dt := 1 / rateHz
	var s []float64
	peak := 0.0
	for i := 0; ; i++ {
		t := float64(i) * dt
		v := f(t)
		s = append(s, v)
		peak = math.Max(peak, v)
		if t > tPeak && v/analytic < tailCut {
			break
		}
	}
	for i := range s {
		s[i] /= peak
	}
	return Template{Samples: s}
}

// MaxRise returns the largest sample-to-sample increase of the template.
func (t Template) MaxRise() float64 {
	m := 0.0
	for i := 0; i+1 < len(t.Samples); i++ {
		m = math.Max(m, t.Samples[i+1]-t.Samples[i])
	}
	return m
}

// MaxFall returns the largest sample-to-sample decrease of the template.
func (t Template) MaxFall() float64 {
	m := 0.0
	for i := 0; i+1 < len(t.Samples); i++ {
		m = math.Max(m, t.Samples[i]-t.Samples[i+1])
	}
	return m
}
