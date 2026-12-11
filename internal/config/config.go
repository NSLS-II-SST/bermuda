// Package config holds the BERMUDA simulator configuration: defaults, TOML
// loading and validation.
package config

import (
	"fmt"

	"github.com/BurntSushi/toml"
)

// Line is one emission line of the simulated spectrum.
type Line struct {
	EnergyEV float64 `toml:"energy_ev"`
	Weight   float64 `toml:"weight"`
	SigmaEV  float64 `toml:"sigma_ev"`
}

// Gain describes the energy -> pulse height (phi0) curve.
type Gain struct {
	Kind         string       `toml:"kind"`          // "saturating" | "polynomial" | "table"
	ASat         float64      `toml:"a_sat"`         // saturating: A = ASat*(1-exp(-E/ESat)) (phi0)
	ESat         float64      `toml:"e_sat"`         // eV
	Coeffs       []float64    `toml:"coeffs"`        // polynomial in E (eV): A = sum c_i E^i
	Table        [][2]float64 `toml:"table"`         // [[eV, phi0], ...]
	ScaleSpread  float64      `toml:"scale_spread"`  // per-channel sigma of a multiplicative scale (fraction)
	NonlinSpread float64      `toml:"nonlin_spread"` // per-channel sigma of the non-linear parameter (ESat, or c_2) (fraction)
}

// Config is the full simulator configuration.
type Config struct {
	Host           string  `toml:"host"`
	Port           int     `toml:"port"`
	NChan          int     `toml:"nchan"`
	NSource        int     `toml:"nsource"`
	FirstChan      int     `toml:"first_chan"`
	Gaps           int     `toml:"gaps"`
	RateHz         float64 `toml:"rate_hz"`          // samples/s/channel
	NoiseSigma     float64 `toml:"noise_sigma"`      // phi0
	BaselineRange  float64 `toml:"baseline_range"`   // phi0, baselines uniform in +-range/2
	PulseRateHz    float64 `toml:"pulse_rate_hz"`    // pulses/s/channel
	RiseS          float64 `toml:"rise_s"`           // template time constant (s)
	FallS          float64 `toml:"fall_s"`           // template time constant (s)
	PulseSign      int     `toml:"pulse_sign"`       // +1 | -1
	Encoding       string  `toml:"encoding"`         // "phase" | "raw"
	DetectorFWHMEV float64 `toml:"detector_fwhm_ev"` // intrinsic detector resolution
	Lines          []Line  `toml:"lines"`
	Gain           Gain    `toml:"gain"`
	Seed           int64   `toml:"seed"`          // 0 = time-based
	DropPct        float64 `toml:"drop_pct"`      // percent of packets dropped
	StatusEvery    float64 `toml:"status_every"`  // seconds
	UnwrapCheck    string  `toml:"unwrap_check"`  // "error" | "warn"
	CurvesOut      string  `toml:"curves_out"`    // per-channel curve dump path ("" = stdout)
	EnergyMaxEV    float64 `toml:"energy_max_ev"` // highest photon energy (incl. widths) accepted at runtime; gain checks cover [0, this]
	ControlAddr    string  `toml:"control_addr"`  // HTTP control listen address ("" = no control server)
}

// Default returns the 4-channel default configuration.
func Default() Config {
	return Config{
		Host:           "localhost",
		Port:           4000,
		NChan:          4,
		NSource:        1,
		RateHz:         200000,
		NoiseSigma:     0.002,
		BaselineRange:  0.2,
		PulseRateHz:    20,
		RiseS:          50e-6,
		FallS:          1e-3,
		PulseSign:      1,
		Encoding:       "phase",
		DetectorFWHMEV: 2.0,
		Lines: []Line{
			{EnergyEV: 277, Weight: 1, SigmaEV: 0.5},
			{EnergyEV: 525, Weight: 1, SigmaEV: 0.5},
			{EnergyEV: 705, Weight: 1, SigmaEV: 0.5},
			{EnergyEV: 851, Weight: 1, SigmaEV: 0.5},
			{EnergyEV: 930, Weight: 1, SigmaEV: 0.5},
		},
		Gain: Gain{
			Kind:         "saturating",
			ASat:         8,
			ESat:         2000,
			ScaleSpread:  0.05,
			NonlinSpread: 0.05,
		},
		StatusEvery: 5,
		UnwrapCheck: "error",
		EnergyMaxEV: 1100,
	}
}

// Load returns Default() overlaid by the TOML file at path. Unknown keys are
// an error.
func Load(path string) (Config, error) {
	c := Default()
	md, err := toml.DecodeFile(path, &c)
	if err != nil {
		return Config{}, fmt.Errorf("config %s: %w", path, err)
	}
	if u := md.Undecoded(); len(u) > 0 {
		return Config{}, fmt.Errorf("config %s: unknown key %s", path, u[0])
	}
	return c, nil
}

// Validate checks all fields against their allowed ranges. Errors name the
// offending TOML key.
func (c Config) Validate() error {
	switch {
	case c.NChan < 1 || c.NChan > 512:
		return fmt.Errorf("nchan %d out of range 1..512", c.NChan)
	case c.NSource < 1 || c.NSource > 4:
		return fmt.Errorf("nsource %d out of range 1..4", c.NSource)
	case c.RateHz < 1000 || c.RateHz > 500000:
		return fmt.Errorf("rate_hz %g out of range 1000..500000", c.RateHz)
	case c.PulseSign != 1 && c.PulseSign != -1:
		return fmt.Errorf("pulse_sign %d must be +1 or -1", c.PulseSign)
	case c.Encoding != "phase" && c.Encoding != "raw":
		return fmt.Errorf("encoding %q must be \"phase\" or \"raw\"", c.Encoding)
	case c.DropPct < 0 || c.DropPct > 100:
		return fmt.Errorf("drop_pct %g out of range 0..100", c.DropPct)
	case c.UnwrapCheck != "error" && c.UnwrapCheck != "warn":
		return fmt.Errorf("unwrap_check %q must be \"error\" or \"warn\"", c.UnwrapCheck)
	case !(c.RiseS > 0):
		return fmt.Errorf("rise_s %g must be > 0", c.RiseS)
	case !(c.FallS > 0):
		return fmt.Errorf("fall_s %g must be > 0", c.FallS)
	case !(c.RiseS < c.FallS):
		return fmt.Errorf("rise_s %g must be < fall_s %g", c.RiseS, c.FallS)
	case !(c.NoiseSigma >= 0):
		return fmt.Errorf("noise_sigma %g must be >= 0", c.NoiseSigma)
	case !(c.PulseRateHz >= 0):
		return fmt.Errorf("pulse_rate_hz %g must be >= 0", c.PulseRateHz)
	case !(c.StatusEvery > 0):
		return fmt.Errorf("status_every %g must be > 0", c.StatusEvery)
	case !(c.EnergyMaxEV > 0):
		return fmt.Errorf("energy_max_ev %g must be > 0", c.EnergyMaxEV)
	case len(c.Lines) == 0:
		return fmt.Errorf("lines: at least one line required")
	}
	for i, l := range c.Lines {
		if l.Weight < 0 {
			return fmt.Errorf("lines[%d].weight %g is negative", i, l.Weight)
		}
	}
	switch c.Gain.Kind {
	case "saturating", "polynomial", "table":
	default:
		return fmt.Errorf("gain.kind %q must be saturating, polynomial or table", c.Gain.Kind)
	}
	return nil
}
