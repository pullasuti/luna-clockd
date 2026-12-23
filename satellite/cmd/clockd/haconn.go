package main

// Staying alive when Home Assistant goes away (TODO "HA unreachable / wrong URL
// robustness", clock #2 2026-11-26). Four parts:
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
//   - after a network cut Home Assistant's old connection must not keep the
//     voice assistant from its new one: a silent connection is dropped
//     (apiListener, apiIdleTimeout) and a subscription on a new connection
//     takes the assistant over (voiceHold). TODO "Voice subscription not
//     restored after a network cut", 2026-12-04. A connection that is silent
//     only because Home Assistant is waiting for us (it pings just when it has
//     received nothing for 20 s) is pinged instead (apiPinger).

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/protobuf/proto"

	esphome "github.com/ygelfand/go-esphome-device"
	"github.com/ygelfand/go-esphome-device/api"
)

const (
	apiWriteTimeout = 5 * time.Second  // one frame; a healthy HA takes milliseconds
	apiPingAfter    = 30 * time.Second // nothing from HA for this long: a PingRequest, again while it stays quiet
	apiIdleTimeout  = 90 * time.Second // without any frame from HA, answered pings or not: HA's own patience
	haQueueLen      = 128              // mic blocks (~10 ms each) and wake events
	dialTimeout     = 3 * time.Second  // audio URLs: LAN or a quick internet host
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

// apiListener notes where the last Home Assistant connection came from and, with idle > 0,
// drops connections that have gone silent (idleConn).
type apiListener struct {
	net.Listener
	peer *atomic.Value // string: IP
	idle time.Duration // apiIdleTimeout; 0 leaves reads unbounded
}

func (l apiListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err == nil {
		if l.idle > 0 {
			c = idleConn{Conn: c, idle: l.idle}
		}
		if a, ok := c.RemoteAddr().(*net.TCPAddr); ok && !a.IP.IsLoopback() {
			l.peer.Store(a.IP.String())
		}
	}
	return c, err
}

// idleConn bounds every read. The server only drops a connection, and releases what it
// subscribed to, when its read returns, and nothing else bounds that read: a connection whose
// peer vanished without a FIN or RST (Wi-Fi down, router rebooted) stayed open until something
// was written to it, holding the voice assistant. One that reaches the idle time is closed as if
// Home Assistant had closed it, and Home Assistant's next connection gets the voice assistant.
// A live one doesn't: every frame from Home Assistant renews the time, its own ping (every 20 s,
// but only while we send it nothing) or the answer to apiPinger's.
type idleConn struct {
	net.Conn
	idle time.Duration
}

func (c idleConn) Read(p []byte) (int, error) {
	if err := c.SetReadDeadline(time.Now().Add(c.idle)); err != nil {
		return 0, err
	}
	return c.Conn.Read(p)
}

// apiPinger pings a Home Assistant that has gone silent, so that idleConn keeps its connection.
//
// idleConn's time took Home Assistant's ping every 20 s for granted. aioesphomeapi pings only
// when it has received nothing from the device for 20 s, and any frame from the device cancels
// the pending ping (connection.py: _send_pending_ping = False on every message). A clock that
// reports state or logs every few seconds never gets a ping, and may get no frame at all for
// minutes: its connection reached apiIdleTimeout, was closed, Home Assistant reconnected, and so
// on. So the device pings: nothing from Home Assistant for apiPingAfter, one PingRequest, again
// every apiPingAfter while it stays quiet. aioesphomeapi answers it
// (_handle_ping_request_internal, PingResponse), which renews the idle time like any frame; a
// peer that can't answer is closed at apiIdleTimeout as before. First in the handler chain.
//
// The chain sees what the chain is given: Home Assistant's requests and the PingResponse. The
// frames the library answers itself (Home Assistant's own PingRequest, Hello, ...) don't pass
// here, so when Home Assistant pings and the device is silent both ping: one empty frame more
// per quiet period, and nothing to anyone. The library-side patch in docs/ sees every frame.
type apiPinger struct {
	log   *slog.Logger
	after time.Duration
	mu    sync.Mutex
	conns map[*esphome.Conn]*connPinger
}

func newAPIPinger(log *slog.Logger, after time.Duration) *apiPinger {
	return &apiPinger{log: log, after: after, conns: map[*esphome.Conn]*connPinger{}}
}

// Handle notes the frame for its connection, starting the pinger at the first, and passes on.
func (p *apiPinger) Handle(_ context.Context, c *esphome.Conn, _ proto.Message) error {
	now := time.Now().UnixNano()
	p.mu.Lock()
	defer p.mu.Unlock()
	if cp := p.conns[c]; cp != nil {
		cp.last.Store(now)
		return nil
	}
	cp := &connPinger{c: c, log: p.log, after: p.after, quit: make(chan struct{})}
	cp.last.Store(now)
	p.conns[c] = cp
	go cp.run()
	return nil
}

// ConnClosed is the server's notice, which the chain passes on.
func (p *apiPinger) ConnClosed(c *esphome.Conn) {
	p.mu.Lock()
	cp := p.conns[c]
	delete(p.conns, c)
	p.mu.Unlock()
	if cp != nil {
		close(cp.quit)
	}
}

// connPinger is one connection's quiet clock: a ping when no frame has come for after, another
// after every ping that went unanswered, until the connection closes. last is renewed by Handle
// (the read loop); the timer, and sent, belong to run alone.
type connPinger struct {
	c     *esphome.Conn
	log   *slog.Logger
	after time.Duration
	last  atomic.Int64 // UnixNano of the last frame from Home Assistant
	sent  atomic.Int64 // UnixNano of the last ping; 0 until the first
	quit  chan struct{}
}

func (p *connPinger) run() {
	t := time.NewTimer(p.after)
	defer t.Stop()
	for {
		select {
		case <-p.quit:
			return
		case <-t.C:
		}
		// A frame came since the timer was set: the quiet period starts over.
		if d := time.Until(p.due()); d > 0 {
			t.Reset(d)
			continue
		}
		p.log.Debug("Home Assistant silent; ping sent")
		p.sent.Store(time.Now().UnixNano())
		if err := p.c.Send(&api.PingRequest{}); err != nil {
			return // the write timeout has closed it; the read loop follows with ConnClosed
		}
		t.Reset(p.after)
	}
}

// due is when the next ping is due: after the last frame, or after the last ping.
func (p *connPinger) due() time.Time {
	return time.Unix(0, max(p.last.Load(), p.sent.Load())).Add(p.after)
}

// voiceHold is the satellite with one rule added: a voice subscription on a new connection
// takes the assistant over instead of being refused ("another client already holds the voice
// assistant"). Home Assistant subscribes once per connection and never again on it, so a stale
// hold is a deaf satellite until a restart: on the Dot (2026-12-04, echo_dot_2/docs/halo-m5.md)
// Home Assistant came back after a network cut, was refused by its own old connection, and
// reset that one 15 s later, which left nothing subscribed. The old connection stays open
// for everything else (entities, logs, pings); Home Assistant closes it itself. In the chain
// in place of the bare satellite.
//
// The library keeps the holder to itself, and ConnClosed is its one way to release a
// connection, so that is what takes the old hold away before the satellite handles the new
// request. Under one lock with the satellite's own handling, so a close can't slip in between.
type voiceHold struct {
	sat  *esphome.VoiceSatellite
	log  *slog.Logger
	mu   sync.Mutex
	conn *esphome.Conn // the connection that last subscribed
}

func (h *voiceHold) Handle(ctx context.Context, c *esphome.Conn, msg proto.Message) error {
	m, ok := msg.(*api.SubscribeVoiceAssistantRequest)
	if !ok {
		return h.sat.Handle(ctx, c, msg)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if old := h.conn; m.GetSubscribe() && old != nil && old != c {
		h.log.Info("Home Assistant subscribed to the voice assistant on a new connection; releasing the old one")
		h.sat.ConnClosed(old)
	}
	err := h.sat.Handle(ctx, c, m)
	if m.GetSubscribe() {
		h.conn = c
	} else if h.conn == c { // another connection's unsubscribe is not the holder's
		h.conn = nil
	}
	return err
}

// ConnClosed is the server's notice, which the chain passes on; here the satellite's own
// handler is not in the chain.
func (h *voiceHold) ConnClosed(c *esphome.Conn) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.conn == c {
		h.conn = nil
	}
	h.sat.ConnClosed(c)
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
