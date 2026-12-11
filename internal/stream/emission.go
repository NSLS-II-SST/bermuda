package stream

import (
	"fmt"
	"math"
	"sync/atomic"

	"github.com/NSLS-II-SST/bermuda/internal/config"
	"github.com/NSLS-II-SST/bermuda/internal/gain"
)

// Emission is the runtime-changeable part of the simulation: the total pulse
// rate (summed over all channels of all sources, split equally) and the
// emission lines that replace the energy source. Rate 0 with no lines is
// noise only.
type Emission struct {
	RateHz float64
	Lines  []config.Line
}

// snapshot is an immutable published emission.
type snapshot struct{ em Emission }

// Control holds the current Emission. Set validates and publishes it; each
// source goroutine picks up the latest snapshot once per block.
type Control struct {
	cfg     config.Config
	curves  []gain.Curve
	initial *snapshot // the config emission Run builds its channels from
	snap    atomic.Pointer[snapshot]
}

// NewControl returns a Control starting at the config emission
// (cfg.PulseRateHz per channel over all channels, cfg.Lines).
func NewControl(cfg config.Config, curves []gain.Curve) *Control {
	c := &Control{cfg: cfg, curves: curves}
	c.initial = &snapshot{em: Emission{
		RateHz: cfg.PulseRateHz * float64(cfg.NChan*cfg.NSource),
		Lines:  append([]config.Line(nil), cfg.Lines...),
	}}
	c.snap.Store(c.initial)
	return c
}

// Get returns a copy of the current emission.
func (c *Control) Get() Emission {
	e := c.snap.Load().em
	e.Lines = append([]config.Line(nil), e.Lines...)
	return e
}

// Set validates e and publishes it; on error the previous state is kept.
// Weights must be >= 0 and sum to > 0 unless the rate is 0; every line,
// widened by 3 natural sigma and the detector FWHM, must lie in
// [0, EnergyMaxEV]; the gain curves must stay monotonic and unwrap-safe up
// to the highest energy used.
func (c *Control) Set(e Emission) error {
	if math.IsNaN(e.RateHz) || math.IsInf(e.RateHz, 0) || e.RateHz < 0 {
		return fmt.Errorf("rate_hz %g must be finite and >= 0", e.RateHz)
	}
	sum, top := 0.0, 0.0
	for i, l := range e.Lines {
		switch {
		case !(l.Weight >= 0) || math.IsInf(l.Weight, 0):
			return fmt.Errorf("lines[%d].weight %g must be finite and >= 0", i, l.Weight)
		case !(l.SigmaEV >= 0) || math.IsInf(l.SigmaEV, 0):
			return fmt.Errorf("lines[%d].sigma_ev %g must be finite and >= 0", i, l.SigmaEV)
		case math.IsNaN(l.EnergyEV) || math.IsInf(l.EnergyEV, 0):
			return fmt.Errorf("lines[%d].energy_ev %g must be finite", i, l.EnergyEV)
		}
		margin := 3*l.SigmaEV + c.cfg.DetectorFWHMEV
		if lo, hi := l.EnergyEV-margin, l.EnergyEV+margin; lo < 0 || hi > c.cfg.EnergyMaxEV {
			return fmt.Errorf("lines[%d]: %g eV +-%g eV (3 sigma + detector FWHM) outside [0, %g] eV",
				i, l.EnergyEV, margin, c.cfg.EnergyMaxEV)
		}
		sum += l.Weight
		top = math.Max(top, l.EnergyEV+margin)
	}
	if e.RateHz > 0 && !(sum > 0) {
		return fmt.Errorf("rate_hz %g > 0 needs lines with positive total weight", e.RateHz)
	}
	if top > 0 {
		if err := gain.CheckAll(c.curves, 0, top); err != nil {
			return fmt.Errorf("gain: %w", err)
		}
		if err := checkUnwrapAt(c.cfg, c.curves, top); err != nil {
			return err
		}
	}
	e.Lines = append([]config.Line(nil), e.Lines...)
	c.snap.Store(&snapshot{em: e})
	return nil
}
