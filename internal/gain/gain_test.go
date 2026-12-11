package gain

import (
	"math"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/NSLS-II-SST/bermuda/internal/config"
)

func satGain() config.Gain {
	return config.Gain{Kind: "saturating", ASat: 8, ESat: 2000}
}

func TestSaturating(t *testing.T) {
	c, err := New(satGain())
	if err != nil {
		t.Fatal(err)
	}
	if c.Height(0) != 0 {
		t.Errorf("Height(0) = %g", c.Height(0))
	}
	want := 8 * (1 - math.Exp(-1))
	if got := c.Height(2000); math.Abs(got-want) > 1e-9 {
		t.Errorf("Height(2000) = %g, want %g", got, want)
	}
	prev := c.Height(0)
	for e := 1.0; e <= 3000; e++ {
		h := c.Height(e)
		if h <= prev {
			t.Fatalf("not increasing at %g eV", e)
		}
		prev = h
	}
}

func TestPolynomial(t *testing.T) {
	c, err := New(config.Gain{Kind: "polynomial", Coeffs: []float64{0, 0.004, -2e-7}})
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Height(1000); math.Abs(got-3.8) > 1e-12 {
		t.Errorf("Height(1000) = %g, want 3.8", got)
	}
}

func tableGain(pts ...[2]float64) config.Gain {
	return config.Gain{Kind: "table", Table: pts}
}

func TestTableInterpolates(t *testing.T) {
	c, err := New(tableGain([2]float64{0, 0}, [2]float64{500, 2}, [2]float64{1000, 3.5}))
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Height(250); got != 1 {
		t.Errorf("Height(250) = %g", got)
	}
	if got := c.Height(750); got != 2.75 {
		t.Errorf("Height(750) = %g", got)
	}
}

func TestTableRejectsNonMonotonic(t *testing.T) {
	_, err := New(tableGain([2]float64{0, 0}, [2]float64{500, 2}, [2]float64{1000, 1.5}))
	if err == nil || !strings.Contains(err.Error(), "monotonic") {
		t.Errorf("err = %v, want monotonic", err)
	}
	_, err = New(tableGain([2]float64{0, 0}, [2]float64{1000, 2}, [2]float64{500, 3}))
	if err == nil || !strings.Contains(err.Error(), "sorted") {
		t.Errorf("err = %v, want sorted", err)
	}
}

func TestHeightOutsideTableRange(t *testing.T) {
	c, err := New(tableGain([2]float64{0, 0}, [2]float64{500, 2}, [2]float64{1000, 3.5}))
	if err != nil {
		t.Fatal(err)
	}
	// Linear extrapolation from the last segment (slope 0.003/eV).
	if got := c.Height(2000); math.Abs(got-6.5) > 1e-12 {
		t.Errorf("Height(2000) = %g, want 6.5", got)
	}
	if got := c.Height(-10); got != 0 {
		t.Errorf("Height(-10) = %g, want 0", got)
	}
	if err := CheckMonotonic(c, 0, 1100); err != nil {
		t.Error(err)
	}
}

func TestPerChannelSpread(t *testing.T) {
	g := satGain()
	g.ScaleSpread, g.NonlinSpread = 0.05, 0.05
	nom, _ := New(g)
	a, err := PerChannel(g, 4, rand.New(rand.NewPCG(1, 1)))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := PerChannel(g, 4, rand.New(rand.NewPCG(1, 1)))
	n := nom.Height(1000)
	distinct := map[float64]bool{}
	for i := range a {
		h := a[i].Height(1000)
		distinct[h] = true
		if math.Abs(h/n-1) > 0.25 {
			t.Errorf("channel %d: %g vs nominal %g", i, h, n)
		}
		if h != b[i].Height(1000) {
			t.Errorf("channel %d not reproducible", i)
		}
		if a[i].Describe() == "" {
			t.Error("empty Describe")
		}
	}
	if len(distinct) != 4 {
		t.Errorf("curves not distinct: %v", distinct)
	}
	g.ScaleSpread, g.NonlinSpread = 0, 0
	z, _ := PerChannel(g, 4, rand.New(rand.NewPCG(1, 1)))
	for i := range z {
		if z[i].Height(1000) != n {
			t.Errorf("channel %d differs from nominal with zero spread", i)
		}
	}
}

func TestPerChannelTableSpread(t *testing.T) {
	g := tableGain([2]float64{0, 0}, [2]float64{500, 2}, [2]float64{1000, 3.5})
	g.ScaleSpread, g.NonlinSpread = 0.05, 0.05
	cs, err := PerChannel(g, 3, rand.New(rand.NewPCG(2, 2)))
	if err != nil {
		t.Fatal(err)
	}
	if cs[0].Height(750) == cs[1].Height(750) {
		t.Error("table channels identical")
	}
}

func TestPerChannelNonMonotonicRejected(t *testing.T) {
	// Nominal peak at c1/(-2 c2) = 1200 eV; spread pushes some channel's
	// turnover below 1000 eV.
	g := config.Gain{Kind: "polynomial", Coeffs: []float64{0, 0.004, -0.004 / 2400}, NonlinSpread: 0.5}
	cs, err := PerChannel(g, 8, rand.New(rand.NewPCG(1, 1)))
	if err != nil {
		t.Fatal(err)
	}
	err = CheckAll(cs, 0, 1000)
	if err == nil || !strings.Contains(err.Error(), "channel ") || !strings.Contains(err.Error(), "not monotonic") {
		t.Fatalf("err = %v", err)
	}
	// Single-curve check on the nominal curve passes.
	nom, _ := New(g)
	if err := CheckMonotonic(nom, 0, 1000); err != nil {
		t.Error(err)
	}
}

func TestMaxHeight(t *testing.T) {
	c, _ := New(satGain())
	if got, want := MaxHeight(c, 3000), c.Height(3000); got != want {
		t.Errorf("MaxHeight = %g, want %g", got, want)
	}
}
