package stream

import (
	"fmt"
	"math"
	"math/rand/v2"

	"github.com/usnistgov/dastard/packets"
)

const (
	headerVersion   = 10
	sourceID        = 20
	maxPayloadBytes = 8000
	timestampRate   = 1e8 // timestamp counts per second
)

// Packetizer turns interleaved samples of one source into dastard packets.
type Packetizer struct {
	pkt             *packets.Packet // reused for every packet of this source
	nchan           int
	maxFrames       int    // whole frames per packet
	countsPerSample uint64 // timestamp counts per sample
	sent            uint64 // frames sent so far
}

// NewPacketizer makes a packetizer for a source of nchan channels, the first
// being channel chanOffset, sampled at rateHz. seed picks the random initial
// sequence number. It panics if nchan is so large that one frame exceeds the
// payload limit.
func NewPacketizer(nchan, chanOffset int, rateHz float64, seed int64) *Packetizer {
	if nchan < 1 || nchan*2 > maxPayloadBytes {
		panic(fmt.Sprintf("stream: nchan %d out of range 1..%d", nchan, maxPayloadBytes/2))
	}
	r := rand.New(rand.NewPCG(uint64(seed), 0x6261686d))
	return &Packetizer{
		pkt:             packets.NewPacket(headerVersion, sourceID, r.Uint32(), chanOffset),
		nchan:           nchan,
		maxFrames:       maxPayloadBytes / (2 * nchan),
		countsPerSample: uint64(math.Round(timestampRate / rateHz)),
	}
}

// Pack splits interleaved (interleaved[ch+nchan*j] = channel ch, sample j)
// into packets of whole frames, at most 8000 payload bytes each, and calls emit
// for each. The slice passed to emit is only valid during the call; emit must
// copy it to keep it. len(interleaved) must be a multiple of nchan.
func (p *Packetizer) Pack(interleaved []int16, emit func([]byte)) {
	if len(interleaved)%p.nchan != 0 {
		panic(fmt.Sprintf("stream: %d samples is not a multiple of nchan %d", len(interleaved), p.nchan))
	}
	dims := []int16{int16(p.nchan)}
	for len(interleaved) > 0 {
		n := min(len(interleaved)/p.nchan, p.maxFrames)
		c := p.sent * p.countsPerSample
		// The timestamp must be set before NewData, which sizes the header.
		if err := p.pkt.SetTimestamp(packets.MakeTimestamp(uint16(c>>32), uint32(c), timestampRate)); err != nil {
			panic(err)
		}
		if err := p.pkt.NewData(interleaved[:n*p.nchan], dims); err != nil {
			panic(err) // cannot happen: payload is within the packet limit
		}
		emit(p.pkt.Bytes())
		p.sent += uint64(n)
		interleaved = interleaved[n*p.nchan:]
	}
}
