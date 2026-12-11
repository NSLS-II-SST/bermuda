package stream

import (
	"math/rand/v2"
	"testing"

	"github.com/NSLS-II-SST/bermuda/internal/config"
	"github.com/NSLS-II-SST/bermuda/internal/energy"
	"github.com/NSLS-II-SST/bermuda/internal/gain"
	"github.com/NSLS-II-SST/bermuda/internal/signal"
)

// BenchmarkChannelSecond generates, encodes and packs one second of one
// channel at 200 kHz in 10 ms blocks, as Run does. ns/op is CPU time per
// channel-second; chan/core is how many such channels one core sustains.
func BenchmarkChannelSecond(b *testing.B) {
	cfg := config.Default()
	cfg.NChan = 1
	curve, err := gain.New(cfg.Gain)
	if err != nil {
		b.Fatal(err)
	}
	src, err := energy.NewLines(cfg.Lines)
	if err != nil {
		b.Fatal(err)
	}
	tmpl := signal.NewTemplate(cfg.RiseS, cfg.FallS, cfg.RateHz)
	ch := signal.NewChannel(cfg, 0, curve, src, tmpl, rand.New(rand.NewPCG(1, 2)))
	pk := NewPacketizer(1, 0, cfg.RateHz, 1)
	const block, blocks = 2000, 100
	phi := make([]float64, block)
	raw := make([]int16, block)
	sink := 0
	emit := func(p []byte) { sink += len(p) }
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for k := 0; k < blocks; k++ {
			ch.Fill(phi)
			for j, v := range phi {
				raw[j] = EncodePhase(v)
			}
			pk.Pack(raw, emit)
		}
	}
	b.StopTimer()
	nsPerOp := float64(b.Elapsed().Nanoseconds()) / float64(b.N)
	b.ReportMetric(1e9/nsPerOp, "chan/core")
	if sink == 0 {
		b.Fatal("nothing packed")
	}
}
