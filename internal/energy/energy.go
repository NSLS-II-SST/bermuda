// Package energy draws photon energies from a weighted set of emission lines.
package energy

import (
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"sort"

	"github.com/NSLS-II-SST/bermuda/internal/config"
)

// Source produces photon energies in eV, before detector resolution.
type Source interface {
	Next(r *rand.Rand) float64
}

type lines struct {
	lines []config.Line
	cum   []float64 // cumulative weights, normalized so the last entry is 1
}

// NewLines returns a Source choosing line i with probability proportional to
// its weight and adding Gaussian natural width SigmaEV.
func NewLines(ls []config.Line) (Source, error) {
	if len(ls) == 0 {
		return nil, errors.New("energy: no lines")
	}
	cum := make([]float64, len(ls))
	total := 0.0
	for i, l := range ls {
		if l.Weight < 0 {
			return nil, fmt.Errorf("energy: lines[%d].weight %g is negative", i, l.Weight)
		}
		total += l.Weight
		cum[i] = total
	}
	if total <= 0 {
		return nil, errors.New("energy: line weights sum to zero")
	}
	for i := range cum {
		cum[i] /= total
	}
	cum[len(cum)-1] = 1
	return &lines{lines: append([]config.Line(nil), ls...), cum: cum}, nil
}

func (s *lines) Next(r *rand.Rand) float64 {
	u := r.Float64()
	i := sort.SearchFloat64s(s.cum, u)
	// Skip zero-weight lines when u lands exactly on a shared cumulative value.
	for i < len(s.cum)-1 && s.lines[i].Weight == 0 {
		i++
	}
	l := s.lines[i]
	return l.EnergyEV + l.SigmaEV*r.NormFloat64()
}

// Range returns the energy span covered by the lines out to nsigma natural
// widths on each side.
func Range(ls []config.Line, nsigma float64) (eMin, eMax float64) {
	eMin, eMax = math.Inf(1), math.Inf(-1)
	for _, l := range ls {
		eMin = math.Min(eMin, l.EnergyEV-nsigma*l.SigmaEV)
		eMax = math.Max(eMax, l.EnergyEV+nsigma*l.SigmaEV)
	}
	return eMin, eMax
}
