package stream

import (
	"bytes"
	"math"
	"math/rand/v2"
	"testing"

	"github.com/NSLS-II-SST/bermuda/internal/config"
	"github.com/NSLS-II-SST/bermuda/internal/energy"
	"github.com/NSLS-II-SST/bermuda/internal/gain"
	"github.com/NSLS-II-SST/bermuda/internal/signal"
	"github.com/usnistgov/dastard/packets"
)

func TestEncodePhaseWraps(t *testing.T) {
	cases := []struct {
		phi  float64
		want int16
	}{{0, 0}, {0.25, 16384}, {0.5, -32768}, {1.25, 16384}, {-0.25, -16384}}
	for _, c := range cases {
		if got := EncodePhase(c.phi); got != c.want {
			t.Errorf("EncodePhase(%g) = %d, want %d", c.phi, got, c.want)
		}
	}
}

func TestEncodeRawClamps(t *testing.T) {
	cases := []struct {
		phi  float64
		want int16
	}{{0, 0}, {0.25, 1024}, {-0.25, -1024}, {100, math.MaxInt16}, {-100, math.MinInt16}}
	for _, c := range cases {
		if got := EncodeRaw(c.phi); got != c.want {
			t.Errorf("EncodeRaw(%g) = %d, want %d", c.phi, got, c.want)
		}
	}
}

// unwrapLikeDastard mirrors dastard v0.3.10 PhaseUnwrapper.UnwrapInPlace with
// fractionBits 16, lowBitsToDrop 4 and the given bias/pulse sign. The result is
// in units of 1/4096 phi0.
func unwrapLikeDastard(raw []int16, bias bool, sign int, resetAfter int) []float64 {
	const fractionBits, drop = 16, 4
	biasLevel := 0
	if bias {
		biasLevel = int(math.Round(0.38 * 65536))
		if sign < 0 {
			biasLevel = -biasLevel
		}
	}
	twoPi := uint16(1) << (fractionBits - drop)
	onePi := int16(1) << (fractionBits - drop - 1)
	b := int16(biasLevel>>drop) % int16(twoPi)
	upper, lower := b+onePi, b-onePi
	var resetOffset uint16
	if sign > 0 {
		resetOffset = twoPi
	} else {
		resetOffset = uint16(-2 * int(twoPi))
	}
	offset := resetOffset
	var last uint16
	resetCount := 0
	out := make([]float64, len(raw))
	for i, r := range raw {
		v := uint16(r) >> drop
		step := int16(v - last)
		last = v
		if step > upper {
			offset -= twoPi
		} else if step < lower {
			offset += twoPi
		}
		if offset == resetOffset {
			resetCount = 0
		} else {
			resetCount++
			if resetCount > resetAfter {
				offset = resetOffset
				resetCount = 0
			}
		}
		out[i] = float64(v + offset)
	}
	return out
}

func TestUnwrapRecoversPhi(t *testing.T) {
	cfg := config.Default()
	curve, err := gain.New(cfg.Gain)
	if err != nil {
		t.Fatal(err)
	}
	src, err := energy.NewLines(cfg.Lines)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := signal.NewTemplate(cfg.RiseS, cfg.FallS, cfg.RateHz)
	ch := signal.NewChannel(cfg, 0, curve, src, tmpl, rand.New(rand.NewPCG(7, 1)))
	n := int(cfg.RateHz)
	phi := make([]float64, n)
	ch.Fill(phi)
	raw := make([]int16, n)
	for i, p := range phi {
		raw[i] = EncodePhase(p)
	}
	un := unwrapLikeDastard(raw, true, cfg.PulseSign, 20000)
	k := math.Round(phi[0] - un[0]/4096)
	for i := range phi {
		if d := math.Abs(un[i]/4096 - (phi[i] - k)); d > 1.5/4096 {
			t.Fatalf("sample %d: unwrapped %g vs phi-k %g (k=%g), diff %g", i, un[i]/4096, phi[i]-k, k, d)
		}
	}
}

func fillInterleaved(nchan, n int, off int) []int16 {
	d := make([]int16, nchan*n)
	for j := 0; j < n; j++ {
		for c := 0; c < nchan; c++ {
			d[c+nchan*j] = int16(off + c*7 + j*3)
		}
	}
	return d
}

func TestPacketRoundTrip(t *testing.T) {
	const nchan, chanOffset, block = 4, 8, 2000
	p := NewPacketizer(nchan, chanOffset, 200000, 1)
	var in []int16
	var bufs [][]byte
	for b := 0; b < 3; b++ {
		d := fillInterleaved(nchan, block, b*block)
		in = append(in, d...)
		p.Pack(d, func(x []byte) { bufs = append(bufs, append([]byte(nil), x...)) })
	}
	var out []int16
	frames := 0
	var lastSeq uint32
	var lastTS uint64
	var lastFrames int
	for i, b := range bufs {
		pk, err := packets.ReadPacket(bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		if n, o := pk.ChannelInfo(); n != nchan || o != chanOffset {
			t.Fatalf("ChannelInfo = %d,%d", n, o)
		}
		data := pk.Data.([]int16)
		if len(data)*2 > 8000 {
			t.Fatalf("payload %d bytes", len(data)*2)
		}
		ts := pk.Timestamp()
		if ts == nil || ts.Rate != 1e8 {
			t.Fatalf("bad timestamp %+v", ts)
		}
		if i > 0 {
			if pk.SequenceNumber() != lastSeq+1 {
				t.Fatalf("packet %d seq %d after %d", i, pk.SequenceNumber(), lastSeq)
			}
			if want := lastTS + uint64(lastFrames)*500; ts.T != want {
				t.Fatalf("packet %d ts %d, want %d", i, ts.T, want)
			}
		}
		lastSeq, lastTS, lastFrames = pk.SequenceNumber(), ts.T, pk.Frames()
		frames += pk.Frames()
		out = append(out, data...)
	}
	if frames != 3*block {
		t.Fatalf("frames = %d", frames)
	}
	if len(out) != len(in) {
		t.Fatalf("len out %d in %d", len(out), len(in))
	}
	for i := range in {
		if in[i] != out[i] {
			t.Fatalf("sample %d: %d != %d", i, out[i], in[i])
		}
	}
}

func TestPacketSizeManyChannels(t *testing.T) {
	const nchan, n = 512, 50
	p := NewPacketizer(nchan, 0, 200000, 2)
	count := 0
	p.Pack(fillInterleaved(nchan, n, 0), func(x []byte) {
		pk, err := packets.ReadPacket(bytes.NewReader(x))
		if err != nil {
			t.Fatal(err)
		}
		data := pk.Data.([]int16)
		if len(data)%nchan != 0 || len(data)*2 > 8000 || pk.Frames() != len(data)/nchan {
			t.Fatalf("bad packet: %d samples, %d frames", len(data), pk.Frames())
		}
		count += pk.Frames()
	})
	if count != n {
		t.Fatalf("frames %d want %d", count, n)
	}
}
