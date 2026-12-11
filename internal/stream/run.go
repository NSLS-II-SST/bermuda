package stream

import (
	"context"
	"fmt"
	"log"
	"math"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"time"

	"github.com/NSLS-II-SST/bermuda/internal/config"
	"github.com/NSLS-II-SST/bermuda/internal/energy"
	"github.com/NSLS-II-SST/bermuda/internal/gain"
	"github.com/NSLS-II-SST/bermuda/internal/signal"
)

const (
	blockSeconds = 0.01 // samples generated and paced per block, per channel
	fwhmPerSigma = 2.3548200450309493
)

// Stats are counters updated by Run. All fields are atomic and may be read
// from another goroutine while Run is running. A Stats must not be copied.
type Stats struct {
	Packets atomic.Uint64 // packets handed to out
	Pulses  atomic.Uint64 // pulses in the blocks sent
	Dropped atomic.Uint64 // packets skipped because of DropPct
	Frames  atomic.Uint64 // frames (samples per channel) sent, summed over sources
	behind  atomic.Int64  // latest schedule shortfall, ns
}

// Behind returns the latest schedule shortfall reported by any source
// (0 when on time).
func (s *Stats) Behind() time.Duration { return time.Duration(s.behind.Load()) }

// EnergyRange returns the energies to check the gain curves over: the lines
// out to 3 natural widths, the top widened by 3 detector sigmas.
func EnergyRange(cfg config.Config) (eMin, eMax float64) {
	eMin, eMax = energy.Range(cfg.Lines, 3)
	return eMin, eMax + 3*cfg.DetectorFWHMEV/fwhmPerSigma
}

// CheckUnwrap runs the dastard unwrap safety check for the largest pulse any
// of the curves produces over [0, max(EnergyRange top, EnergyMaxEV)]. It returns nil for the raw
// encoding, which is not unwrapped. curves must already have passed
// gain.CheckAll over that range (see CheckEnergyRange).
func CheckUnwrap(cfg config.Config, curves []gain.Curve) error {
	if cfg.Encoding != "phase" {
		return nil
	}
	return checkUnwrapAt(cfg, curves, maxEnergy(cfg))
}

// maxEnergy is the highest energy the startup checks cover:
// max(EnergyRange top, cfg.EnergyMaxEV).
func maxEnergy(cfg config.Config) float64 {
	_, eMax := EnergyRange(cfg)
	return math.Max(eMax, cfg.EnergyMaxEV)
}

// checkUnwrapAt is CheckUnwrap for photons up to eMax.
func checkUnwrapAt(cfg config.Config, curves []gain.Curve, eMax float64) error {
	if cfg.Encoding != "phase" {
		return nil
	}
	maxHeight := 0.0
	for _, c := range curves {
		maxHeight = math.Max(maxHeight, gain.MaxHeight(c, eMax))
	}
	tmpl := signal.NewTemplate(cfg.RiseS, cfg.FallS, cfg.RateHz)
	return signal.UnwrapSafe(maxHeight, tmpl, cfg.NoiseSigma, cfg.BaselineRange, cfg.PulseSign)
}

// CheckEnergyRange returns the energy interval [0, max(EnergyRange top,
// cfg.EnergyMaxEV)] over which startup checks the gain curves.
func CheckEnergyRange(cfg config.Config) (eMin, eMax float64) { return 0, maxEnergy(cfg) }

// Run streams cfg.NSource sources in real time until ctx is done, then
// returns nil. curves holds one curve per channel over all sources (source
// s, local channel i at index s*NChan+i). Source s carries channels from
// FirstChan + s*(NChan+Gaps). Each packet is passed to out(source, bytes);
// the slice is valid only during the call. If out is nil, source s is sent
// by UDP to Host:Port+s; Host is re-resolved every 2 s, so a restarted
// dastard with a new address is followed. ctl, if non-nil, changes the pulse
// rate and lines while running; nil keeps the static config. cfg.Seed is used as given (0 is a valid seed here).
//
// Run validates cfg, checks the curves are monotonic over EnergyRange and
// runs CheckUnwrap: with UnwrapCheck "error" a failure is returned before
// anything is sent, with "warn" it is logged.
func Run(ctx context.Context, cfg config.Config, curves []gain.Curve, ctl *Control, out func(source int, b []byte), stats *Stats) error {
	return runWith(ctx, cfg, curves, ctl, out, stats, lookupIP, targetResolveEvery)
}

// runWith is Run with the host resolver and re-resolution interval injected.
func runWith(ctx context.Context, cfg config.Config, curves []gain.Curve, ctl *Control, out func(source int, b []byte), stats *Stats,
	resolve resolver, resolveEvery time.Duration) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	if n := cfg.NChan * cfg.NSource; len(curves) != n {
		return fmt.Errorf("run: %d gain curves for %d channels", len(curves), n)
	}
	eMin, eMax := CheckEnergyRange(cfg)
	if err := gain.CheckAll(curves, eMin, eMax); err != nil {
		return fmt.Errorf("gain: %w", err)
	}
	if err := CheckUnwrap(cfg, curves); err != nil {
		if cfg.UnwrapCheck == "error" {
			return err
		}
		log.Printf("WARNING: %v (unwrap_check = \"warn\": sending anyway)", err)
	}

	if out == nil {
		t, err := newUDPTarget(cfg.Host, cfg.Port, resolve)
		if err != nil {
			return err
		}
		defer t.conn.Close()
		var rwg sync.WaitGroup
		rwg.Add(1)
		go func() { defer rwg.Done(); t.follow(ctx, resolveEvery) }()
		defer rwg.Wait()
		out = t.send
	}

	if ctl == nil {
		ctl = NewControl(cfg, curves)
	}
	var wg sync.WaitGroup
	for s := range cfg.NSource {
		src, err := energy.NewLines(cfg.Lines)
		if err != nil {
			return err
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			runSource(ctx, cfg, s, curves[s*cfg.NChan:(s+1)*cfg.NChan], src, ctl, out, stats)
		}()
	}
	wg.Wait()
	return nil
}

// runSource generates, paces and sends one source until ctx is done.
func runSource(ctx context.Context, cfg config.Config, s int, curves []gain.Curve, src energy.Source, ctl *Control,
	out func(int, []byte), stats *Stats) {
	nchan := cfg.NChan
	seed := uint64(cfg.Seed)
	rng := rand.New(rand.NewPCG(seed, 0x736f7572+uint64(s)))     // signal stream of this goroutine
	dropRng := rand.New(rand.NewPCG(seed, 0x64726f70+uint64(s))) // kept apart so drop_pct leaves the signal unchanged
	tmpl := signal.NewTemplate(cfg.RiseS, cfg.FallS, cfg.RateHz)
	chans := make([]*signal.Channel, nchan)
	for i := range chans {
		chans[i] = signal.NewChannel(cfg, s*nchan+i, curves[i], src, tmpl, rng)
	}
	encode := EncodePhase
	if cfg.Encoding == "raw" {
		encode = EncodeRaw
	}
	block := max(1, int(math.Round(cfg.RateHz*blockSeconds)))
	phi := make([][]float64, nchan)
	for i := range phi {
		phi[i] = make([]float64, block)
	}
	inter := make([]int16, nchan*block)
	pk := NewPacketizer(nchan, cfg.FirstChan+s*(nchan+cfg.Gaps), cfg.RateHz, cfg.Seed+int64(s))
	dropP := cfg.DropPct / 100
	emit := func(b []byte) {
		if dropP > 0 && dropRng.Float64() < dropP {
			stats.Dropped.Add(1)
			return
		}
		out(s, b)
		stats.Packets.Add(1)
	}

	timer := time.NewTimer(time.Hour)
	timer.Stop()
	sleep := func(d time.Duration) {
		timer.Reset(d)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
		}
	}
	pacer := NewPacer(cfg.RateHz, time.Now, sleep)

	seen := ctl.initial
	perChan := 1 / float64(cfg.NChan*cfg.NSource)
	for ctx.Err() == nil {
		if snap := ctl.snap.Load(); snap != seen {
			seen = snap
			applyEmission(chans, snap.em, perChan)
		}
		pulses := 0
		for i, ch := range chans {
			pulses += ch.Fill(phi[i])
			for j, v := range phi[i] {
				inter[i+nchan*j] = encode(v)
			}
		}
		behind := pacer.Wait(block)
		if ctx.Err() != nil {
			return
		}
		stats.behind.Store(int64(behind))
		pk.Pack(inter, emit)
		stats.Pulses.Add(uint64(pulses))
		stats.Frames.Add(uint64(block))
	}
}

// applyEmission switches chans to e, each carrying rate perChan*e.RateHz.
// The snapshot was validated by Control.Set, so building the source cannot
// fail unless the rate is 0 with no usable lines (then there are no pulses).
func applyEmission(chans []*signal.Channel, e Emission, perChan float64) {
	rate := e.RateHz * perChan
	var src energy.Source
	if rate > 0 {
		var err error
		if src, err = energy.NewLines(e.Lines); err != nil {
			log.Printf("WARNING: emission rejected at apply: %v", err)
			rate = 0
		}
	}
	for _, ch := range chans {
		ch.SetSource(src, rate)
	}
}
