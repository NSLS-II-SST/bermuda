package energy

import (
	"math"
	"math/rand/v2"
	"testing"

	"github.com/NSLS-II-SST/bermuda/internal/config"
)

func TestLinesHistogram(t *testing.T) {
	src, err := NewLines([]config.Line{
		{EnergyEV: 277, Weight: 1, SigmaEV: 0.5},
		{EnergyEV: 525, Weight: 3, SigmaEV: 0.5},
	})
	if err != nil {
		t.Fatal(err)
	}
	r := rand.New(rand.NewPCG(1, 1))
	const n = 200000
	var cnt [2]float64
	var sum, sum2 [2]float64
	for i := 0; i < n; i++ {
		e := src.Next(r)
		k := 0
		if e > 400 {
			k = 1
		}
		d := e - []float64{277, 525}[k]
		cnt[k]++
		sum[k] += d
		sum2[k] += d * d
	}
	if f := cnt[1] / n; math.Abs(f-0.75) > 0.01 {
		t.Errorf("fraction near 525 = %g", f)
	}
	for k := range cnt {
		mean := sum[k] / cnt[k]
		std := math.Sqrt(sum2[k]/cnt[k] - mean*mean)
		if math.Abs(mean) > 0.01 {
			t.Errorf("line %d mean offset %g", k, mean)
		}
		if math.Abs(std/0.5-1) > 0.02 {
			t.Errorf("line %d std %g", k, std)
		}
	}
}

func TestLinesRejectZeroWeight(t *testing.T) {
	if _, err := NewLines([]config.Line{{EnergyEV: 1, Weight: 0, SigmaEV: 1}}); err == nil {
		t.Error("want error")
	}
	if _, err := NewLines(nil); err == nil {
		t.Error("want error for no lines")
	}
}

func TestRange(t *testing.T) {
	lo, hi := Range([]config.Line{
		{EnergyEV: 277, Weight: 1, SigmaEV: 0.5},
		{EnergyEV: 930, Weight: 1, SigmaEV: 1},
	}, 5)
	if lo != 274.5 || hi != 935 {
		t.Errorf("Range = %g, %g", lo, hi)
	}
}
