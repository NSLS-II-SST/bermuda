package stream

import "time"

// Pacer releases samples on an absolute schedule anchored at its start time:
// sample n is due at start + n/rate. Because the schedule never moves, there
// is no drift, and after a stall only the deficit is caught up (no burst
// beyond it).
type Pacer struct {
	start    time.Time
	rateHz   float64
	released int64 // samples released so far
	now      func() time.Time
	sleep    func(time.Duration)
}

// NewPacer starts a schedule now at rateHz samples/s. now and sleep are the
// clock (time.Now and time.Sleep, or fakes in tests).
func NewPacer(rateHz float64, now func() time.Time, sleep func(time.Duration)) *Pacer {
	return &Pacer{start: now(), rateHz: rateHz, now: now, sleep: sleep}
}

// Wait releases nsamples more samples: it sleeps until the last of them is
// due. If that time has already passed it does not sleep and returns how far
// behind the schedule the caller is.
func (p *Pacer) Wait(nsamples int) (behind time.Duration) {
	p.released += int64(nsamples)
	due := p.start.Add(time.Duration(float64(p.released) * 1e9 / p.rateHz))
	d := due.Sub(p.now())
	if d > 0 {
		p.sleep(d)
		return 0
	}
	return -d
}
