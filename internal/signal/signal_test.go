package signal

import (
	"math"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/NSLS-II-SST/bermuda/internal/config"
	"github.com/NSLS-II-SST/bermuda/internal/energy"
	"github.com/NSLS-II-SST/bermuda/internal/gain"
)

func testCfg() config.Config {
	c := config.Default()
	c.NoiseSigma = 0
	c.BaselineRange = 0.2
	c.PulseRateHz = 0
	c.DetectorFWHMEV = 0
	c.Lines = []config.Line{{EnergyEV: 1000, Weight: 1, SigmaEV: 0}}
	return c
}

func newTestChannel(t *testing.T, c config.Config, g config.Gain, seed uint64) (*Channel, gain.Curve, Template) {
	t.Helper()
	curve, err := gain.New(g)
	if err != nil {
		t.Fatal(err)
	}
	src, err := energy.NewLines(c.Lines)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := NewTemplate(c.RiseS, c.FallS, c.RateHz)
	return NewChannel(c, 0, curve, src, tmpl, rand.New(rand.NewPCG(seed, 1))), curve, tmpl
}

func satGain() config.Gain {
	return config.Gain{Kind: "saturating", ASat: 8, ESat: 2000}
}

func TestTemplatePeakAndLength(t *testing.T) {
	tm := NewTemplate(50e-6, 1e-3, 200000)
	peak := 0.0
	for _, v := range tm.Samples {
		peak = math.Max(peak, v)
	}
	if math.Abs(peak-1) > 1e-12 {
		t.Errorf("peak %v, want 1", peak)
	}
	if tm.Samples[0] != 0 {
		t.Errorf("first sample %v, want 0", tm.Samples[0])
	}
	if last := tm.Samples[len(tm.Samples)-1]; last >= 1e-4 {
		t.Errorf("last sample %v, want < 1e-4", last)
	}
	if max := 20 * 1e-3 * 200000; float64(len(tm.Samples)) >= max {
		t.Errorf("length %d, want < %v", len(tm.Samples), max)
	}
	if tm.MaxRise() <= 0 || tm.MaxFall() <= 0 {
		t.Errorf("MaxRise %v MaxFall %v, want > 0", tm.MaxRise(), tm.MaxFall())
	}
}

func TestTemplatePanicsOnBadInput(t *testing.T) {
	for _, a := range [][3]float64{{0, 1e-3, 2e5}, {50e-6, 0, 2e5}, {1e-3, 50e-6, 2e5}, {1e-3, 1e-3, 2e5}, {50e-6, 1e-3, 0}} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("NewTemplate%v did not panic", a)
				}
			}()
			NewTemplate(a[0], a[1], a[2])
		}()
	}
}

func TestPoissonRate(t *testing.T) {
	c := testCfg()
	c.PulseRateHz = 100
	ch, _, _ := newTestChannel(t, c, satGain(), 1)
	buf := make([]float64, 2000)
	total := 0
	for i := 0; i < int(200*c.RateHz)/len(buf); i++ {
		total += ch.Fill(buf)
	}
	if want, tol := 20000.0, 4*math.Sqrt(20000); math.Abs(float64(total)-want) > tol {
		t.Errorf("pulses %d, want %v +- %v", total, want, tol)
	}
}

// fillBlocks fills nblocks blocks of size n and returns the concatenation.
func fillBlocks(ch *Channel, n, nblocks int) []float64 {
	out := make([]float64, 0, n*nblocks)
	buf := make([]float64, n)
	for i := 0; i < nblocks; i++ {
		ch.Fill(buf)
		out = append(out, buf...)
	}
	return out
}

func TestBlockBoundaryPulse(t *testing.T) {
	c := testCfg()
	a, _, tm := newTestChannel(t, c, satGain(), 5)
	b, _, _ := newTestChannel(t, c, satGain(), 5)
	a.forcePulse(1990, 3)
	b.forcePulse(10, 3)
	xa := fillBlocks(a, 2000, 3)
	xb := fillBlocks(b, 2000, 3)
	if a.baseline != b.baseline {
		t.Fatal("baselines differ; same seed expected")
	}
	n := 2 * len(tm.Samples)
	for i := 0; i < n; i++ {
		da := xa[1990+i] - a.baseline
		db := xb[10+i] - b.baseline
		if math.Abs(da-db) > 1e-12 {
			t.Fatalf("sample %d after pulse: %v vs %v", i, da, db)
		}
	}
	if xa[1990+5]-a.baseline == 0 {
		t.Error("pulse not present")
	}
}

func TestPileupSums(t *testing.T) {
	c := testCfg()
	mk := func(seed uint64) *Channel { ch, _, _ := newTestChannel(t, c, satGain(), seed); return ch }
	both, p1, p2 := mk(3), mk(3), mk(3)
	both.forcePulse(100, 2)
	both.forcePulse(130, 1.5)
	p1.forcePulse(100, 2)
	p2.forcePulse(130, 1.5)
	xb, x1, x2 := fillBlocks(both, 1000, 4), fillBlocks(p1, 1000, 4), fillBlocks(p2, 1000, 4)
	base := both.baseline
	for i := range xb {
		if d := (xb[i] - base) - ((x1[i] - base) + (x2[i] - base)); math.Abs(d) > 1e-12 {
			t.Fatalf("sample %d: pile-up differs from sum by %v", i, d)
		}
	}
}

// isolatedPeaks returns the heights of pulses that stand alone: the maximum of
// each run above thr (relative to base) is kept only if the whole template-long
// window around it equals peak*template, i.e. no other pulse overlaps.
func isolatedPeaks(x []float64, base, thr float64, tm Template) []float64 {
	pk := 0
	for i, v := range tm.Samples {
		if v > tm.Samples[pk] {
			pk = i
		}
	}
	var out []float64
	for i := 0; i < len(x); {
		if x[i]-base <= thr {
			i++
			continue
		}
		best, j := i, i
		for ; j < len(x) && x[j]-base > thr; j++ {
			if x[j] > x[best] {
				best = j
			}
		}
		i = j
		start := best - pk
		if start < 1 || start+len(tm.Samples) >= len(x) {
			continue
		}
		h := x[best] - base
		ok := math.Abs(x[start-1]-base) < 1e-9 && math.Abs(x[start+len(tm.Samples)]-base) < 1e-9
		for k := 0; ok && k < len(tm.Samples); k++ {
			ok = math.Abs(x[start+k]-base-h*tm.Samples[k]) < 1e-9
		}
		if ok {
			out = append(out, h)
		}
	}
	return out
}

func TestHeightsFollowGain(t *testing.T) {
	c := testCfg()
	c.PulseRateHz = 5
	ch, curve, tm := newTestChannel(t, c, satGain(), 7)
	x := fillBlocks(ch, 2000, 1000) // 10 s
	want := curve.Height(1000)
	peaks := isolatedPeaks(x, ch.baseline, 0.5*want, tm)
	if len(peaks) < 20 {
		t.Fatalf("only %d isolated peaks", len(peaks))
	}
	for _, p := range peaks {
		if math.Abs(p-want) > 1e-6 {
			t.Fatalf("peak %v, want %v", p, want)
		}
	}
}

func TestDetectorResolution(t *testing.T) {
	c := testCfg()
	c.RiseS, c.FallS = 10e-6, 100e-6 // short pulses so many are isolated
	c.PulseRateHz = 100
	c.DetectorFWHMEV = 4
	g := config.Gain{Kind: "polynomial", Coeffs: []float64{0, 0.003}}
	ch, _, tm := newTestChannel(t, c, g, 11)
	x := fillBlocks(ch, 2000, 6000) // 60 s
	peaks := isolatedPeaks(x, ch.baseline, 0.5*3, tm)
	if len(peaks) < 3000 {
		t.Fatalf("only %d isolated peaks", len(peaks))
	}
	var s, s2 float64
	for _, p := range peaks {
		s += p
		s2 += p * p
	}
	n := float64(len(peaks))
	mean := s / n
	sd := math.Sqrt(s2/n-mean*mean) / 0.003
	if want := 4 / 2.3548; math.Abs(sd-want)/want > 0.05 {
		t.Errorf("resolution sigma %v eV, want %v +- 5%%", sd, want)
	}
}

func TestEnergyClampedAtZero(t *testing.T) {
	c := testCfg()
	c.Lines = []config.Line{{EnergyEV: 0, Weight: 1}}
	c.DetectorFWHMEV = 50
	c.PulseRateHz = 1000
	ch, _, _ := newTestChannel(t, c, satGain(), 2)
	for _, v := range fillBlocks(ch, 2000, 50) {
		if v < ch.baseline-1e-12 {
			t.Fatalf("sample %v below baseline %v: negative energy not clamped", v, ch.baseline)
		}
	}
}

func TestNegativeSign(t *testing.T) {
	c := testCfg()
	c.PulseSign = -1
	ch, curve, _ := newTestChannel(t, c, satGain(), 4)
	ch.forcePulse(50, 2)
	x := fillBlocks(ch, 1000, 1)
	lo := math.Inf(1)
	for _, v := range x {
		lo = math.Min(lo, v-ch.baseline)
	}
	if math.Abs(lo+2) > 1e-12 {
		t.Errorf("min %v, want -2", lo)
	}
	_ = curve
}

func TestFillNoAlloc(t *testing.T) {
	c := testCfg()
	c.NoiseSigma = 0.002
	c.PulseRateHz = 500
	c.DetectorFWHMEV = 2
	ch, _, _ := newTestChannel(t, c, satGain(), 9)
	buf := make([]float64, 2000)
	ch.Fill(buf)
	if a := testing.AllocsPerRun(200, func() { ch.Fill(buf) }); a != 0 {
		t.Errorf("Fill allocates %v per run", a)
	}
}

func TestUnwrapSafetyRejectsFastPulse(t *testing.T) {
	tm := NewTemplate(50e-6, 1e-3, 200000)
	if err := UnwrapSafe(20, tm, 0.002, 0.2, +1); err == nil {
		t.Error("height 20: want error")
	}
	fast := NewTemplate(1e-6, 1e-3, 200000)
	err := UnwrapSafe(5, fast, 0.002, 0.2, +1)
	if err == nil || !strings.Contains(err.Error(), "rise") {
		t.Errorf("fast rise: got %v, want error mentioning rise", err)
	}
	if err := UnwrapSafe(3.2, tm, 0.002, 0.2, +1); err != nil {
		t.Errorf("defaults: %v", err)
	}
	// Sign -1 swaps limits: a fast fall (height*MaxFall) is now the 0.88 limit
	// and the rise the 0.12 limit.
	if err := UnwrapSafe(3.2, tm, 0.002, 0.2, -1); err == nil || !strings.Contains(err.Error(), "rise") {
		t.Errorf("sign -1: got %v, want rise error (0.12 limit)", err)
	}
	// Range error names "range".
	if err := UnwrapSafe(14, tm, 0.002, 0.2, +1); err == nil || !strings.Contains(err.Error(), "range") {
		t.Errorf("range: got %v", err)
	}
}

func TestSetSourceRateZeroStopsPulses(t *testing.T) {
	c := testCfg()
	c.PulseRateHz = 2000
	ch, _, _ := newTestChannel(t, c, satGain(), 12)
	if n := countPulses(ch, 50); n == 0 {
		t.Fatal("no pulses before SetSource")
	}
	ch.SetSource(nil, 0)
	if n := countPulses(ch, 50); n != 0 {
		t.Errorf("%d pulses after rate 0", n)
	}
	src, err := energy.NewLines(c.Lines)
	if err != nil {
		t.Fatal(err)
	}
	ch.SetSource(src, 2000)
	if n := countPulses(ch, 50); n == 0 {
		t.Error("no pulses after rate restored")
	}
}

func countPulses(ch *Channel, blocks int) int {
	buf := make([]float64, 2000)
	n := 0
	for i := 0; i < blocks; i++ {
		n += ch.Fill(buf)
	}
	return n
}
