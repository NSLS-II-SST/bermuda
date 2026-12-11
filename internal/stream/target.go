package stream

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/netip"
	"sync/atomic"
	"time"
)

// targetResolveEvery is how often the destination host is re-resolved, so a
// restarted dastard container with a new IP is followed.
const targetResolveEvery = 2 * time.Second

// resolver returns the current IP address of host.
type resolver func(host string) (net.IP, error)

// lookupIP resolves host, preferring an IPv4 address.
func lookupIP(host string) (net.IP, error) {
	ips, err := net.LookupIP(host)
	if err != nil {
		return nil, err
	}
	for _, ip := range ips {
		if ip.To4() != nil {
			return ip, nil
		}
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("no address for %s", host)
	}
	return ips[0], nil
}

// udpTarget sends packets of source s to host:port+s from one unconnected
// socket. The host is resolved off the hot path by follow; send only loads
// the current address, so it neither blocks nor allocates.
type udpTarget struct {
	host    string
	port    int
	resolve resolver
	conn    *net.UDPConn
	addr    atomic.Pointer[netip.Addr] // nil until the first successful resolution
	failing bool                       // a resolution failure has been logged (follow only)
}

// newUDPTarget opens the socket and resolves host once. A resolution failure
// is logged, not returned: follow keeps trying and nothing is sent until it
// succeeds.
func newUDPTarget(host string, port int, resolve resolver) (*udpTarget, error) {
	conn, err := net.ListenUDP("udp", nil)
	if err != nil {
		return nil, fmt.Errorf("run: udp socket: %w", err)
	}
	t := &udpTarget{host: host, port: port, resolve: resolve, conn: conn}
	t.update()
	return t, nil
}

// update resolves the host once, switching to and logging a new address.
// On failure the last good address is kept and the failure is logged once
// per outage.
func (t *udpTarget) update() {
	ip, err := t.resolve(t.host)
	var a netip.Addr
	if err == nil {
		var ok bool
		if a, ok = netip.AddrFromSlice(ip); !ok {
			err = fmt.Errorf("invalid address %v", ip)
		}
	}
	if err != nil {
		if !t.failing {
			old := "nothing (no address yet)"
			if p := t.addr.Load(); p != nil {
				old = netip.AddrPortFrom(*p, uint16(t.port)).String()
			}
			log.Printf("target %s:%d: resolve failed, still sending to %s: %v", t.host, t.port, old, err)
			t.failing = true
		}
		return
	}
	t.failing = false
	a = a.Unmap()
	old := t.addr.Load()
	if old != nil && *old == a {
		return
	}
	t.addr.Store(&a)
	now := netip.AddrPortFrom(a, uint16(t.port))
	if old == nil {
		log.Printf("target %s:%d is %s", t.host, t.port, now)
	} else {
		log.Printf("target %s:%d now %s (was %s)", t.host, t.port, now, netip.AddrPortFrom(*old, uint16(t.port)))
	}
}

// follow re-resolves the host every interval until ctx is done.
func (t *udpTarget) follow(ctx context.Context, every time.Duration) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			t.update()
		}
	}
}

// send writes one packet of source s. Write errors (e.g. ICMP port
// unreachable while dastard is down) are ignored: the stream is real time and
// must keep going. Before the first successful resolution packets are
// discarded.
func (t *udpTarget) send(s int, b []byte) {
	if a := t.addr.Load(); a != nil {
		_, _ = t.conn.WriteToUDPAddrPort(b, netip.AddrPortFrom(*a, uint16(t.port+s)))
	}
}
