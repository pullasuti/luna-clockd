package main

// Staying alive when Home Assistant goes away (TODO "HA unreachable / wrong URL
// robustness", clock #2 2026-11-26). Three parts:
//   - every API write has a deadline (esphome.Server.WriteTimeout): a peer that
//     vanished without a reset used to block a Send for minutes, and every
//     other sender, the mic goroutine included, queued behind the
//     connection's write lock; the wake word went dead.
//   - the mic goroutine never sends itself: its messages (wake events, the
//     turn's audio) go through haQueue, one sender goroutine that drops when
//     Home Assistant doesn't keep up.
//   - answer and announcement URLs that can't be reached (HA's own URL set to
//     its Docker bridge address after a restart without LAN) are tried again
//     on the address the API connection comes from, after a short connect
//     timeout instead of the kernel's two minutes.

import (
	"errors"
	"log/slog"
	"net"
	"net/url"
	"sync/atomic"
	"time"
)

const (
	apiWriteTimeout = 5 * time.Second // one frame; a healthy HA takes milliseconds
	haQueueLen      = 128             // mic blocks (~10 ms each) and wake events
	dialTimeout     = 3 * time.Second // audio URLs: LAN or a quick internet host
)

// haQueue sends on behalf of goroutines that must never block on the network.
type haQueue struct {
	log     *slog.Logger
	ch      chan func()
	dropped atomic.Int64
	warned  atomic.Int64 // UnixNano of the last "dropping" line
}

func newHAQueue(log *slog.Logger) *haQueue {
	q := &haQueue{log: log, ch: make(chan func(), haQueueLen)}
	go func() {
		for f := range q.ch {
			f()
		}
	}()
	return q
}

// send queues f, or drops it when the queue is full (a stalled connection:
// the write timeout ends that within apiWriteTimeout).
func (q *haQueue) send(f func()) {
	select {
	case q.ch <- f:
	default:
		n := q.dropped.Add(1)
		now := time.Now().UnixNano()
		if last := q.warned.Load(); now-last > int64(10*time.Second) && q.warned.CompareAndSwap(last, now) {
			q.log.Warn("Home Assistant not keeping up: dropping messages to it", "dropped", n)
		}
	}
}

// haSend runs f on the HA queue (directly without one: tests).
func (d *daemon) haSend(f func()) {
	if d.haq == nil {
		f()
		return
	}
	d.haq.send(f)
}

// apiListener notes where the last Home Assistant connection came from.
type apiListener struct {
	net.Listener
	peer *atomic.Value // string: IP
}

func (l apiListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err == nil {
		if a, ok := c.RemoteAddr().(*net.TCPAddr); ok && !a.IP.IsLoopback() {
			l.peer.Store(a.IP.String())
		}
	}
	return c, err
}

// haPeerIP is the address the API connection last came from ("" = none yet).
func (d *daemon) haPeerIP() string {
	s, _ := d.haPeer.Load().(string)
	return s
}

// dialFailed: the request never reached a server (no route, refused, timed
// out connecting, name not found), so another address may still work.
func dialFailed(err error) bool {
	var op *net.OpError
	return errors.As(err, &op) && op.Op == "dial"
}

// otherHost: ip is set and isn't already u's host (a retry there could help).
func otherHost(u, ip string) bool {
	p, err := url.Parse(u)
	return err == nil && ip != "" && p.Hostname() != "" && p.Hostname() != ip
}
