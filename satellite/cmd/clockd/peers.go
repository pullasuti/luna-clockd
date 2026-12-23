package main

import (
	"context"
	"log/slog"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/libp2p/zeroconf/v2"

	"lenovo-satellite/internal/board"
)

// Other clocks on the network: every clockd advertises its web UI as
// _http._tcp with app=clockd in TXT, and browses for the others, so the web UI
// can offer a clock picker. Only the local network (mDNS); each clock keeps
// its own login.

const (
	peerService = "_http._tcp"
	peerEvery   = time.Minute     // browse interval
	peerListen  = 4 * time.Second // per browse
	peerGone    = 5 * time.Minute // not seen this long: dropped
	peerOffline = 3 * time.Minute // not seen this long: shown as offline
)

// The device kinds a TXT record names (kind=): the clock and the Echo Dot 2.
const (
	kindClock = "clock"
	kindDot   = "dot"
)

// peerKind is the kind a device of kind board advertises.
func peerKind(kind board.Kind) string {
	if kind == board.Biscuit {
		return kindDot
	}
	return kindClock
}

// peerTXT is what this clock advertises next to its web UI: kind always,
// label only when the user set one (config.Label; Load drops one that is
// not valid, so the record stays within DNS-SD's 255 bytes per string).
func peerTXT(name, friendly, label string, kind board.Kind) []string {
	txt := []string{"app=clockd", "id=" + name, "name=" + friendly, "ver=" + version, "path=/", "kind=" + peerKind(kind)}
	if label != "" {
		txt = append(txt, "label="+label)
	}
	return txt
}

// peerServiceTXT is the picker's TXT record for this device as its saved
// settings have it now (the label follows the config).
func (d *daemon) peerServiceTXT() []string {
	return peerTXT(d.name, d.friendly, d.cfg.Get().Label, d.board)
}

// peerTXTChanged tells runMDNS the picker's TXT record may have changed (the
// label, after a save): the records are replaced live, without a restart
// (zeroconf's SetText), and nothing is announced when they are the same.
// Never blocks: with a signal already waiting, the reader takes the newest
// records anyway.
func (d *daemon) peerTXTChanged() {
	select {
	case d.peerTXT <- struct{}{}:
	default:
	}
}

type peer struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Version  string    `json:"version"`
	URL      string    `json:"url"`
	IP       string    `json:"-"` // IPv4, for the wake word vote
	Self     bool      `json:"self"`
	Online   bool      `json:"online"`
	LastSeen time.Time `json:"-"`
	Label    string    `json:"label"` // the user's name for the device ("" = none)
	Kind     string    `json:"kind"`  // kindClock or kindDot
}

// shown is what the picker calls the peer: its label, else its name.
func (p peer) shown() string {
	if p.Label != "" {
		return p.Label
	}
	return p.Name
}

// peerKindOf is the kind of a TXT record: kind= when it says one (clockd
// 1.9+), else from the id: clockd 1.8.x sends no kind, and its Echo Dots
// are "halo-<mac>" (cmd/clockd/names.go).
func peerKindOf(txt map[string]string) string {
	if txt["kind"] == kindDot || txt["kind"] == kindClock {
		return txt["kind"]
	}
	if strings.HasPrefix(txt["id"], dotName+"-") {
		return kindDot
	}
	return kindClock
}

type peerList struct {
	mu   sync.Mutex
	self string
	m    map[string]*peer
}

func newPeers(self string) *peerList { return &peerList{self: self, m: map[string]*peer{}} }

// add records one browse result; only clockd entries, not this clock.
func (p *peerList) add(e *zeroconf.ServiceEntry, now time.Time) {
	txt := map[string]string{}
	for _, t := range e.Text {
		if k, v, ok := strings.Cut(t, "="); ok {
			txt[k] = v
		}
	}
	if txt["app"] != "clockd" || txt["id"] == "" || txt["id"] == p.self || len(e.AddrIPv4) == 0 {
		return
	}
	host := e.AddrIPv4[0].String()
	if e.Port != 80 {
		host = net.JoinHostPort(host, strconv.Itoa(e.Port))
	}
	name := txt["name"]
	if name == "" {
		name = txt["id"]
	}
	p.mu.Lock()
	p.m[txt["id"]] = &peer{ID: txt["id"], Name: name, Version: txt["ver"], URL: "http://" + host + "/",
		IP: e.AddrIPv4[0].String(), LastSeen: now, Label: txt["label"], Kind: peerKindOf(txt)}
	p.mu.Unlock()
}

// list returns the other clocks by the name the picker shows (the label,
// else the name, either way without regard to case), with stale ones
// dropped. Two of the same name keep the order of their ids, so the list
// does not shuffle between browses.
func (p *peerList) list(now time.Time) []peer {
	p.mu.Lock()
	var out []peer
	for id, x := range p.m {
		age := now.Sub(x.LastSeen)
		if age > peerGone {
			delete(p.m, id)
			continue
		}
		c := *x
		c.Online = age <= peerOffline
		out = append(out, c)
	}
	p.mu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		a, b := strings.ToLower(out[i].shown()), strings.ToLower(out[j].shown())
		if a != b {
			return a < b
		}
		if out[i].shown() != out[j].shown() {
			return out[i].shown() < out[j].shown()
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func (p *peerList) run(ctx context.Context, log *slog.Logger) {
	for {
		bctx, cancel := context.WithTimeout(ctx, peerListen)
		ch := make(chan *zeroconf.ServiceEntry, 16)
		done := make(chan struct{})
		go func() {
			for e := range ch {
				p.add(e, time.Now())
			}
			close(done)
		}()
		if err := zeroconf.Browse(bctx, peerService, "local.", ch); err != nil {
			log.Debug("clock discovery", "err", err)
		}
		<-bctx.Done()
		cancel()
		select { // Browse closes ch when it ends; don't hang if it didn't
		case <-done:
		case <-time.After(time.Second):
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(peerEvery):
		}
	}
}
