// Package gain models the non-linear energy -> pulse height (phi0) curves of
// the simulated TES channels.
package gain

import (
	"fmt"
	"math"
	"math/rand/v2"
	"sort"

	"github.com/NSLS-II-SST/bahama/internal/config"
)

// Curve maps photon energy (eV) to pulse height (phi0). Height(E) is 0 for
// E < 0 for every curve kind.
type Curve interface {
	Height(eV float64) float64
	Describe() string
}

type saturating struct{ scale, a, e float64 }

func (c saturating) Height(eV float64) float64 {
	if eV < 0 {
		return 0
	}
	return c.scale * c.a * (1 - math.Exp(-eV/c.e))
}

func (c saturating) Describe() string {
	return fmt.Sprintf("saturating a_sat=%.6g e_sat=%.6g scale=%.6g", c.a, c.e, c.scale)
}

type polynomial struct {
	scale  float64
	coeffs []float64
}

func (c polynomial) Height(eV float64) float64 {
	if eV < 0 {
		return 0
	}
	h := 0.0
	for i := len(c.coeffs) - 1; i >= 0; i-- { // Horner
		h = h*eV + c.coeffs[i]
	}
	return c.scale * h
}

func (c polynomial) Describe() string {
	return fmt.Sprintf("polynomial coeffs=%v scale=%.6g", c.coeffs, c.scale)
}

// table is piecewise linear in (energy/stretch). Below the first point the
// first segment is used, above the last point the last segment is
// extrapolated linearly.
type table struct {
	scale, stretch float64
	pts            [][2]float64
}

func (c table) Height(eV float64) float64 {
	if eV < 0 {
		return 0
	}
	x := eV / c.stretch
	n := len(c.pts)
	i := sort.Search(n, func(i int) bool { return c.pts[i][0] > x }) // first point beyond x
	if i < 1 {
		i = 1
	}
	if i > n-1 {
		i = n - 1
	}
	p0, p1 := c.pts[i-1], c.pts[i]
	return c.scale * (p0[1] + (x-p0[0])*(p1[1]-p0[1])/(p1[0]-p0[0]))
}

func (c table) Describe() string {
	return fmt.Sprintf("table points=%d stretch=%.6g scale=%.6g", len(c.pts), c.stretch, c.scale)
}

// New returns the nominal curve described by g.
func New(g config.Gain) (Curve, error) {
	return build(g, 1, 1)
}

// build makes a curve with multiplicative scale and non-linear parameter
// factor nl (ESat, c2, or table energy-axis stretch).
func build(g config.Gain, scale, nl float64) (Curve, error) {
	switch g.Kind {
	case "saturating":
		if g.ASat <= 0 || g.ESat <= 0 {
			return nil, fmt.Errorf("gain: saturating needs a_sat > 0 and e_sat > 0")
		}
		return saturating{scale: scale, a: g.ASat, e: g.ESat * nl}, nil
	case "polynomial":
		if len(g.Coeffs) == 0 {
			return nil, fmt.Errorf("gain: polynomial needs coeffs")
		}
		co := append([]float64(nil), g.Coeffs...)
		if len(co) >= 3 {
			co[2] *= nl
		}
		return polynomial{scale: scale, coeffs: co}, nil
	case "table":
		if len(g.Table) < 2 {
			return nil, fmt.Errorf("gain: table needs at least 2 points")
		}
		for i := 1; i < len(g.Table); i++ {
			if g.Table[i][0] <= g.Table[i-1][0] {
				return nil, fmt.Errorf("gain: table energies must be sorted strictly increasing (point %d)", i)
			}
			if g.Table[i][1] <= g.Table[i-1][1] {
				return nil, fmt.Errorf("gain: table heights must be monotonic increasing (point %d)", i)
			}
		}
		return table{scale: scale, stretch: nl, pts: append([][2]float64(nil), g.Table...)}, nil
	}
	return nil, fmt.Errorf("gain: unknown kind %q", g.Kind)
}

// PerChannel returns n curves: the nominal curve with scale 1+ScaleSpread*N(0,1)
// and non-linear parameter factor 1+NonlinSpread*N(0,1) drawn per channel.
// For a polynomial without a c2 coefficient only the scale spread applies.
func PerChannel(g config.Gain, n int, r *rand.Rand) ([]Curve, error) {
	out := make([]Curve, n)
	for i := range out {
		scale := 1 + g.ScaleSpread*r.NormFloat64()
		nl := 1 + g.NonlinSpread*r.NormFloat64()
		c, err := build(g, scale, nl)
		if err != nil {
			return nil, err
		}
		out[i] = c
	}
	return out, nil
}

// CheckMonotonic verifies c strictly increases at 1 eV steps over [eMin, eMax].
func CheckMonotonic(c Curve, eMin, eMax float64) error {
	prevE, prev := eMin, c.Height(eMin)
	for e := eMin + 1; e < eMax+1; e++ {
		if e > eMax {
			e = eMax
		}
		h := c.Height(e)
		if !(h > prev) {
			return fmt.Errorf("gain curve not monotonic between %g and %g eV", prevE, e)
		}
		prevE, prev = e, h
		if e == eMax {
			break
		}
	}
	return nil
}

// CheckAll runs CheckMonotonic on every channel curve; errors name the channel.
func CheckAll(curves []Curve, eMin, eMax float64) error {
	for i, c := range curves {
		if err := CheckMonotonic(c, eMin, eMax); err != nil {
			return fmt.Errorf("channel %d: %w", i, err)
		}
	}
	return nil
}

// MaxHeight returns the largest pulse height the curve produces up to eMax.
func MaxHeight(c Curve, eMax float64) float64 {
	return c.Height(eMax)
}

