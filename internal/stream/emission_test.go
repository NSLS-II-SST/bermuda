package stream

import (
	"bytes"
	"context"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/NSLS-II-SST/bermuda/internal/config"
	"github.com/usnistgov/dastard/packets"
)

func newTestControl(t *testing.T) (*Control, config.Config) {
	t.Helper()
	cfg := config.Default()
	cfg.Seed = 7
	return NewControl(cfg, testCurves(t, cfg)), cfg
}

func TestSetRejectsEnergyAboveMax(t *testing.T) {
	c, _ := newTestControl(t)
	before := c.Get()
	err := c.Set(Emission{RateHz: 100, Lines: []config.Line{{EnergyEV: 1500, Weight: 1, SigmaEV: 0.5}}})
	if err == nil || !strings.Contains(err.Error(), "1100") {
		t.Fatalf("err = %v, want energy-above-max error", err)
	}
	after := c.Get()
	if after.RateHz != before.RateHz || len(after.Lines) != len(before.Lines) || after.Lines[0] != before.Lines[0] {
		t.Errorf("state changed after rejected Set: %+v -> %+v", before, after)
	}
}

func TestSetRejectsNegativeWeight(t *testing.T) {
	c, _ := newTestControl(t)
	err := c.Set(Emission{RateHz: 100, Lines: []config.Line{{EnergyEV: 500, Weight: -1, SigmaEV: 0.5}}})
	if err == nil {
		t.Fatal("negative weight accepted")
	}
}

func TestSetRejectsRateWithoutWeight(t *testing.T) {
	c, _ := newTestControl(t)
	if err := c.Set(Emission{RateHz: 100}); err == nil {
		t.Error("rate > 0 with no lines accepted")
	}
	if err := c.Set(Emission{RateHz: 100, Lines: []config.Line{{EnergyEV: 500, Weight: 0}}}); err == nil {
		t.Error("rate > 0 with zero weight sum accepted")
	}
}

func TestSetAcceptsZeroRateNoLines(t *testing.T) {
	c, _ := newTestControl(t)
	if err := c.Set(Emission{RateHz: 0, Lines: nil}); err != nil {
		t.Fatal(err)
	}
	if e := c.Get(); e.RateHz != 0 || len(e.Lines) != 0 {
		t.Errorf("Get = %+v", e)
	}
}

func TestSetCopiesLines(t *testing.T) {
	c, _ := newTestControl(t)
	ls := []config.Line{{EnergyEV: 500, Weight: 1, SigmaEV: 0.5}}
	if err := c.Set(Emission{RateHz: 10, Lines: ls}); err != nil {
		t.Fatal(err)
	}
	ls[0].EnergyEV = 9999
	g := c.Get()
	g.Lines[0].EnergyEV = 8888
	if got := c.Get().Lines[0].EnergyEV; got != 500 {
		t.Errorf("stored line energy %g, want 500", got)
	}
}

func TestRunAppliesRateWithinOneBlock(t *testing.T) {
	cfg := config.Default() // 4 channels, 20 pulses/s each
	cfg.Seed = 11
	curves := testCurves(t, cfg)
	ctl := NewControl(cfg, curves)
	var stats Stats
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() { errc <- Run(ctx, cfg, curves, ctl, func(int, []byte) {}, &stats) }()

	time.Sleep(200 * time.Millisecond)
	if err := ctl.Set(Emission{}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond) // lets blocks already generated drain
	p0 := stats.Pulses.Load()
	time.Sleep(500 * time.Millisecond)
	if d := stats.Pulses.Load() - p0; d != 0 {
		t.Errorf("%d pulses while rate is 0", d)
	}

	if err := ctl.Set(Emission{RateHz: 400, Lines: []config.Line{{EnergyEV: 525, Weight: 1, SigmaEV: 0.5}}}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	p1 := stats.Pulses.Load()
	time.Sleep(2 * time.Second)
	d := float64(stats.Pulses.Load() - p1)
	if mean := 800.0; math.Abs(d-mean) > 3*math.Sqrt(mean) {
		t.Errorf("pulses in 2 s = %g, want %g +- %g", d, mean, 3*math.Sqrt(mean))
	}
	cancel()
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
}

func TestRunAppliesNewLines(t *testing.T) {
	cfg := config.Default()
	cfg.NChan = 1
	cfg.Seed = 5
	cfg.Encoding = "raw" // 4096 counts per phi0, no wrapping
	cfg.NoiseSigma = 0
	cfg.BaselineRange = 0
	cfg.PulseRateHz = 5
	curves := testCurves(t, cfg)
	ctl := NewControl(cfg, curves)

	var mu sync.Mutex
	var samples []int16
	out := func(_ int, b []byte) {
		pk, err := packets.ReadPacket(bytes.NewReader(b))
		if err != nil {
			t.Error(err)
			return
		}
		mu.Lock()
		samples = append(samples, pk.Data.([]int16)...)
		mu.Unlock()
	}
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() { errc <- Run(ctx, cfg, curves, ctl, out, &Stats{}) }()

	time.Sleep(300 * time.Millisecond)
	if err := ctl.Set(Emission{RateHz: 20, Lines: []config.Line{{EnergyEV: 525, Weight: 1, SigmaEV: 0.5}}}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond) // old pulses (1 ms tails) are gone
	mu.Lock()
	start := len(samples)
	mu.Unlock()
	time.Sleep(3 * time.Second)
	cancel()
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	x := append([]int16(nil), samples[start:]...)
	mu.Unlock()

	sigma := math.Hypot(0.5, cfg.DetectorFWHMEV/fwhmPerSigma)
	lo := curves[0].Height(525-5*sigma) * 4096
	hi := curves[0].Height(525+5*sigma) * 4096
	// Isolated pulses: clean baseline from 3 ms to 0.2 ms before the peak,
	// nothing rising in the 1 ms after it.
	const pre, post, win = 600, 200, 60
	n := 0
	for i := pre; i < len(x)-post; i++ {
		v := x[i]
		if v < 200 {
			continue
		}
		peak := true
		for j := i - win; j <= i+win && peak; j++ {
			peak = j == i || x[j] < v || (x[j] == v && j > i)
		}
		clean := peak
		for j := i - pre; j < i-45 && clean; j++ { // rise time to peak is ~30 samples
			clean = x[j] <= 2
		}
		for j := i + 1; j < i+post; j++ {
			clean = clean && x[j] <= x[j-1]+1
		}
		if !clean {
			continue
		}
		n++
		if h := float64(v); h < lo || h > hi {
			t.Errorf("pulse at %d: height %g counts, want in [%g, %g] (525 eV)", i, h, lo, hi)
		}
	}
	if n < 20 {
		t.Fatalf("only %d isolated pulses after the switch, want >= 20", n)
	}
}
