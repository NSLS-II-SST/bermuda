package signal

import (
	"fmt"
	"math"
	"math/rand/v2"

	"github.com/NSLS-II-SST/bermuda/internal/config"
	"github.com/NSLS-II-SST/bermuda/internal/energy"
	"github.com/NSLS-II-SST/bermuda/internal/gain"
)

const fwhmPerSigma = 2.3548200450309493 // 2*sqrt(2*ln 2)

type forced struct {
	sample int64
	height float64
}

// Channel generates one TES channel's raw signal (phi0) block by block. The
// tails of pulses that run past the end of a block are kept in a carry buffer
// and added to the start of the next block, so pulses may straddle blocks and
// pile up.
type Channel struct {
	idx        int
	baseline   float64
	noiseSigma float64
	sign       float64
	fwhmSigma  float64 // detector resolution sigma, eV
	rateHz     float64 // samples/s
	lambda     float64 // random pulses per sample (0 = none)
	curve      gain.Curve
	src        energy.Source
	tmpl       []float64
	rng        *rand.Rand

	carry, next []float64 // pulse tails past the current block, len(tmpl) each
	pos         int64     // absolute index of the next block's first sample
	nextArrival float64   // absolute (fractional) sample index of the next random pulse
	forced      []forced  // test hook pulses not yet rendered
}

// NewChannel builds channel idx. The baseline is drawn uniformly from
// +-BaselineRange/2. It panics if cfg.RateHz <= 0, cfg.PulseRateHz < 0 or
// cfg.NoiseSigma < 0 (constructor preconditions; config.Validate does not
// check these).
func NewChannel(cfg config.Config, idx int, curve gain.Curve, src energy.Source, tmpl Template, r *rand.Rand) *Channel {
	if !(cfg.RateHz > 0) || !(cfg.PulseRateHz >= 0) || !(cfg.NoiseSigma >= 0) {
		panic(fmt.Sprintf("signal: channel %d: need rate_hz > 0, pulse_rate_hz >= 0, noise_sigma >= 0; got %g, %g, %g",
			idx, cfg.RateHz, cfg.PulseRateHz, cfg.NoiseSigma))
	}
	c := &Channel{
		idx:         idx,
		baseline:    (r.Float64() - 0.5) * cfg.BaselineRange,
		noiseSigma:  cfg.NoiseSigma,
		sign:        float64(cfg.PulseSign),
		fwhmSigma:   cfg.DetectorFWHMEV / fwhmPerSigma,
		rateHz:      cfg.RateHz,
		lambda:      cfg.PulseRateHz / cfg.RateHz,
		curve:       curve,
		src:         src,
		tmpl:        tmpl.Samples,
		rng:         r,
		carry:       make([]float64, len(tmpl.Samples)),
		next:        make([]float64, len(tmpl.Samples)),
		nextArrival: math.Inf(1),
	}
	if c.lambda > 0 {
		c.nextArrival = r.ExpFloat64() / c.lambda
	}
	return c
}

// SetSource replaces the energy source and the channel's pulse rate
// (pulses/s). If the rate changes, the next arrival is redrawn from the start
// of the next block (exact, since arrivals are memoryless). Rate 0 means no
// pulses; src may then be nil. It must be called from the goroutine that
// calls Fill, between Fills.
func (c *Channel) SetSource(src energy.Source, pulseRateHz float64) {
	if !(pulseRateHz >= 0) || (pulseRateHz > 0 && src == nil) {
		panic(fmt.Sprintf("signal: channel %d: SetSource needs rate >= 0 and a source when rate > 0; got %g", c.idx, pulseRateHz))
	}
	c.src = src
	lambda := pulseRateHz / c.rateHz
	if lambda == c.lambda {
		return
	}
	c.lambda = lambda
	c.nextArrival = math.Inf(1)
	if lambda > 0 {
		c.nextArrival = float64(c.pos) + c.rng.ExpFloat64()/lambda
	}
}

// forcePulse schedules a pulse of the given height (phi0, before sign) at an
// absolute sample index (0 = first sample of the first Fill). It is a test
// hook and must not be in the past.
func (c *Channel) forcePulse(sampleIdx int64, height float64) {
	if sampleIdx < c.pos {
		panic(fmt.Sprintf("signal: forcePulse at %d is before current position %d", sampleIdx, c.pos))
	}
	c.forced = append(c.forced, forced{sampleIdx, height})
}

// add renders a pulse starting at offset off (0 <= off < len(phi)) into phi
// and, for the part beyond phi, into c.next.
func (c *Channel) add(phi []float64, off int, amp float64) {
	k := len(phi) - off // template samples that land inside phi
	if k > len(c.tmpl) {
		k = len(c.tmpl)
	}
	dst := phi[off : off+k]
	for i, v := range c.tmpl[:k] {
		dst[i] += amp * v
	}
	for i, v := range c.tmpl[k:] {
		c.next[i] += amp * v
	}
}

// Fill writes the next len(phi) samples of the channel (phi0) and returns the
// number of pulses that arrived in them. It does not allocate.
func (c *Channel) Fill(phi []float64) (npulses int) {
	n := len(phi)
	L := len(c.tmpl)

	// Start from the carried tails; whatever the block does not consume
	// moves to the front of the new carry.
	clear(phi)
	clear(c.next)
	copy(phi, c.carry)
	if n < L {
		copy(c.next, c.carry[n:])
	}

	end := c.pos + int64(n)
	for c.nextArrival < float64(end) {
		off := int(int64(c.nextArrival) - c.pos)
		c.add(phi, off, c.sign*c.curve.Height(c.energy()))
		npulses++
		c.nextArrival += c.rng.ExpFloat64() / c.lambda
	}
	for i := 0; i < len(c.forced); {
		f := c.forced[i]
		if f.sample >= end {
			i++
			continue
		}
		c.add(phi, int(f.sample-c.pos), c.sign*f.height)
		npulses++
		c.forced[i] = c.forced[len(c.forced)-1]
		c.forced = c.forced[:len(c.forced)-1]
	}

	if c.noiseSigma > 0 {
		for i := range phi {
			phi[i] += c.baseline + c.rng.NormFloat64()*c.noiseSigma
		}
	} else {
		for i := range phi {
			phi[i] += c.baseline
		}
	}
	c.carry, c.next = c.next, c.carry
	c.pos = end
	return npulses
}

// energy draws one photon energy including detector resolution, clamped >= 0.
func (c *Channel) energy() float64 {
	e := c.src.Next(c.rng)
	if c.fwhmSigma > 0 {
		e += c.fwhmSigma * c.rng.NormFloat64()
	}
	return math.Max(e, 0)
}
