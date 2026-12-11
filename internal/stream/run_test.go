package stream

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"math/rand/v2"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/NSLS-II-SST/bermuda/internal/config"
	"github.com/NSLS-II-SST/bermuda/internal/gain"
	"github.com/usnistgov/dastard/packets"
)

// fakeClock advances only when sleep is called or the test moves it.
type fakeClock struct {
	t      time.Time
	sleeps []time.Duration
}

func (f *fakeClock) now() time.Time { return f.t }
func (f *fakeClock) sleep(d time.Duration) {
	f.sleeps = append(f.sleeps, d)
	f.t = f.t.Add(d)
}

func TestPacerSchedule(t *testing.T) {
	fc := &fakeClock{t: time.Unix(1000, 0)}
	t0 := fc.t
	p := NewPacer(200000, fc.now, fc.sleep)
	for i := 1; i <= 10; i++ {
		fc.t = fc.t.Add(3 * time.Millisecond) // generation work
		if behind := p.Wait(2000); behind != 0 {
			t.Fatalf("wait %d: behind %v", i, behind)
		}
		if want := t0.Add(time.Duration(i) * 10 * time.Millisecond); !fc.t.Equal(want) {
			t.Fatalf("wait %d: woke at %v, want %v", i, fc.t.Sub(t0), want.Sub(t0))
		}
	}
	if len(fc.sleeps) != 10 {
		t.Fatalf("%d sleeps, want 10", len(fc.sleeps))
	}
	for i, d := range fc.sleeps {
		if d != 7*time.Millisecond {
			t.Fatalf("sleep %d = %v, want 7ms", i, d)
		}
	}
}

func TestPacerReportsBehind(t *testing.T) {
	fc := &fakeClock{t: time.Unix(1000, 0)}
	t0 := fc.t
	p := NewPacer(200000, fc.now, fc.sleep)
	// Generation takes 15 ms per 10 ms block: behind grows by 5 ms per block.
	for i := 1; i <= 10; i++ {
		fc.t = fc.t.Add(15 * time.Millisecond)
		behind := p.Wait(2000)
		if want := time.Duration(i) * 5 * time.Millisecond; behind != want {
			t.Fatalf("wait %d: behind %v, want %v", i, behind, want)
		}
	}
	if len(fc.sleeps) != 0 {
		t.Fatalf("slept %v while behind", fc.sleeps)
	}
	// Generation is fast again (no work time). Now = 150 ms, released = 100 ms:
	// exactly 5 blocks may go out without sleeping, then the schedule resumes
	// on the 10 ms marks anchored at start.
	for i := 1; i <= 5; i++ {
		if behind := p.Wait(2000); behind != time.Duration(50-10*i)*time.Millisecond {
			t.Fatalf("catch-up wait %d: behind %v", i, behind)
		}
	}
	if len(fc.sleeps) != 0 {
		t.Fatalf("slept %v during catch-up", fc.sleeps)
	}
	for i := 1; i <= 3; i++ {
		if behind := p.Wait(2000); behind != 0 {
			t.Fatalf("post catch-up wait %d: behind %v", i, behind)
		}
		if want := t0.Add(time.Duration(150+10*i) * time.Millisecond); !fc.t.Equal(want) {
			t.Fatalf("post catch-up wait %d: woke at %v, want %v", i, fc.t.Sub(t0), want.Sub(t0))
		}
	}
	if len(fc.sleeps) != 3 {
		t.Fatalf("sleeps %v, want 3 of 10ms", fc.sleeps)
	}
}

func testCurves(t *testing.T, cfg config.Config) []gain.Curve {
	t.Helper()
	curves, err := gain.PerChannel(cfg.Gain, cfg.NChan*cfg.NSource, rand.New(rand.NewPCG(uint64(cfg.Seed), 3)))
	if err != nil {
		t.Fatal(err)
	}
	return curves
}

func TestRunUDPLoopback(t *testing.T) {
	pc, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	_ = pc.SetReadBuffer(4 << 20)

	cfg := config.Default()
	cfg.Host = "127.0.0.1"
	cfg.Port = pc.LocalAddr().(*net.UDPAddr).Port
	cfg.Seed = 11
	curves := testCurves(t, cfg)

	var got [][]byte
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 65536)
		for {
			n, err := pc.Read(buf)
			if err != nil {
				return
			}
			got = append(got, append([]byte(nil), buf[:n]...))
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	var stats Stats
	if err := Run(ctx, cfg, curves, nil, nil, &stats); err != nil {
		t.Fatal(err)
	}
	_ = pc.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	<-done

	minPackets := 0.4 * (0.5 * 200000 * 4 * 2 / 8000)
	if float64(len(got)) <= minPackets {
		t.Fatalf("received %d packets, want > %g", len(got), minPackets)
	}
	if uint64(len(got)) != stats.Packets.Load() {
		t.Errorf("received %d packets, stats.Packets %d", len(got), stats.Packets.Load())
	}
	var lastSeq uint32
	for i, b := range got {
		pk, err := packets.ReadPacket(bytes.NewReader(b))
		if err != nil {
			t.Fatalf("packet %d: %v", i, err)
		}
		if n, o := pk.ChannelInfo(); n != 4 || o != 0 {
			t.Fatalf("packet %d: ChannelInfo %d,%d", i, n, o)
		}
		if i > 0 && pk.SequenceNumber() != lastSeq+1 {
			t.Fatalf("packet %d: seq %d after %d", i, pk.SequenceNumber(), lastSeq)
		}
		lastSeq = pk.SequenceNumber()
	}
	if stats.Dropped.Load() != 0 {
		t.Errorf("dropped %d at drop_pct 0", stats.Dropped.Load())
	}
	mean := 4 * 20 * 0.5
	if p := float64(stats.Pulses.Load()); math.Abs(p-mean) > 4*math.Sqrt(mean) {
		t.Errorf("pulses %g, want %g +- %g", p, mean, 4*math.Sqrt(mean))
	}
}

func TestRunDropsPackets(t *testing.T) {
	cfg := config.Default()
	cfg.Seed = 5
	cfg.DropPct = 50
	var emitted atomic.Uint64
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	var stats Stats
	err := Run(ctx, cfg, testCurves(t, cfg), nil, func(int, []byte) { emitted.Add(1) }, &stats)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Dropped.Load() == 0 || emitted.Load() == 0 {
		t.Fatalf("dropped %d, emitted %d: want both > 0", stats.Dropped.Load(), emitted.Load())
	}
	if stats.Packets.Load() != emitted.Load() {
		t.Errorf("stats.Packets %d, emitted %d", stats.Packets.Load(), emitted.Load())
	}
}

func TestRunRejectsUnsafe(t *testing.T) {
	cfg := config.Default()
	cfg.Seed = 2
	cfg.Gain.ASat = 30
	cfg.UnwrapCheck = "error"
	curves := testCurves(t, cfg)
	var sent atomic.Uint64
	out := func(int, []byte) { sent.Add(1) }

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	err := Run(ctx, cfg, curves, nil, out, &Stats{})
	if err == nil || !strings.Contains(err.Error(), "unwrap") {
		t.Fatalf("Run error %v, want unwrap error", err)
	}
	if sent.Load() != 0 {
		t.Fatalf("sent %d packets before rejecting", sent.Load())
	}

	cfg.UnwrapCheck = "warn"
	ctx2, cancel2 := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel2()
	if err := Run(ctx2, cfg, curves, nil, out, &Stats{}); err != nil {
		t.Fatalf("warn mode: %v", err)
	}
	if sent.Load() == 0 {
		t.Fatal("warn mode sent nothing")
	}
}

func TestRunRejectsCurveCount(t *testing.T) {
	cfg := config.Default()
	err := Run(context.Background(), cfg, testCurves(t, cfg)[:2], nil, func(int, []byte) {}, &Stats{})
	if err == nil {
		t.Fatal("expected error for 2 curves with 4 channels")
	}
}

// udpCounter counts packets arriving at a UDP listener.
type udpCounter struct {
	conn *net.UDPConn
	n    atomic.Int64
	done chan struct{}
}

func listenCount(t *testing.T, addr *net.UDPAddr) *udpCounter {
	t.Helper()
	c, err := net.ListenUDP("udp", addr)
	if err != nil {
		t.Skipf("cannot listen on %v: %v", addr, err)
	}
	u := &udpCounter{conn: c, done: make(chan struct{})}
	go func() {
		defer close(u.done)
		buf := make([]byte, 65536)
		for {
			if _, err := c.Read(buf); err != nil {
				return
			}
			u.n.Add(1)
		}
	}()
	t.Cleanup(func() { c.Close(); <-u.done })
	return u
}

func TestRunFollowsTargetAddress(t *testing.T) {
	a := listenCount(t, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	port := a.conn.LocalAddr().(*net.UDPAddr).Port
	b := listenCount(t, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 2), Port: port})

	var logBuf safeBuffer
	log.SetOutput(&logBuf)
	defer log.SetOutput(os.Stderr)

	var current atomic.Pointer[net.IP]
	ipA, ipB := net.IPv4(127, 0, 0, 1), net.IPv4(127, 0, 0, 2)
	current.Store(&ipA)
	resolve := func(host string) (net.IP, error) {
		if host != "dastard" {
			t.Errorf("resolved %q, want dastard", host)
		}
		ip := current.Load()
		if ip == nil {
			return nil, errors.New("no such host")
		}
		return *ip, nil
	}

	cfg := config.Default()
	cfg.Host = "dastard"
	cfg.Port = port
	cfg.Seed = 21
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	errc := make(chan error, 1)
	go func() {
		errc <- runWith(ctx, cfg, testCurves(t, cfg), nil, nil, &Stats{}, resolve, 50*time.Millisecond)
	}()

	time.Sleep(300 * time.Millisecond)
	if a.n.Load() == 0 {
		t.Fatal("no packets at A before the outage")
	}
	// Resolution outage: sending continues to the last good address.
	current.Store(nil)
	time.Sleep(300 * time.Millisecond)
	nA := a.n.Load()
	time.Sleep(200 * time.Millisecond)
	if a.n.Load() == nA {
		t.Fatal("sending stopped during the resolution outage")
	}
	// The target moves to B.
	current.Store(&ipB)
	time.Sleep(200 * time.Millisecond)
	nA = a.n.Load()
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if got := a.n.Load(); got != nA {
		t.Errorf("A received %d packets after the switch", got-nA)
	}
	if b.n.Load() == 0 {
		t.Error("no packets at B after the switch")
	}
	logs := logBuf.String()
	if n := strings.Count(logs, "resolve"); n != 1 {
		t.Errorf("%d resolve-failure log lines, want 1:\n%s", n, logs)
	}
	want := fmt.Sprintf("target dastard:%d now 127.0.0.2:%d (was 127.0.0.1:%d)", port, port, port)
	if strings.Count(logs, want) != 1 {
		t.Errorf("log lacks one %q:\n%s", want, logs)
	}
}

// safeBuffer is a bytes.Buffer safe for concurrent log writes.
type safeBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *safeBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *safeBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}
