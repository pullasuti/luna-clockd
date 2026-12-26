package main

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/zeroconf/v2"

	"lenovo-satellite/internal/board"
	"lenovo-satellite/internal/config"
)

// peerEntry is a browse result with TXT records, on IPv4.
func peerEntry(ip string, txt ...string) *zeroconf.ServiceEntry {
	return &zeroconf.ServiceEntry{Port: 80, Text: txt, AddrIPv4: []net.IP{net.ParseIP(ip)}}
}

// hasRecord: the TXT records carry one with this key.
func hasRecord(txt []string, key string) bool {
	for _, s := range txt {
		if strings.HasPrefix(s, key+"=") {
			return true
		}
	}
	return false
}

func TestPeerList(t *testing.T) {
	p := newPeers("lenovo-clock")
	now := time.Now()
	entry := func(port int, ip string, txt ...string) *zeroconf.ServiceEntry {
		e := peerEntry(ip, txt...)
		e.Port = port
		return e
	}
	p.add(entry(80, "10.0.0.9", "app=clockd", "id=lenovo-clock-4e5f", "name=Lenovo Smart Clock 4E5F", "ver=0.53.0"), now.Add(-4*time.Minute))
	p.add(entry(8080, "10.0.0.7", "app=clockd", "id=kitchen"), now)
	p.add(entry(80, "10.0.0.8", "app=clockd", "id=lenovo-clock"), now) // this clock
	p.add(entry(80, "10.0.0.3", "id=printer"), now)                    // not a clock
	p.add(entry(80, "10.0.0.4", "app=clockd", "id=old"), now.Add(-6*time.Minute))
	got := p.list(now)
	if len(got) != 2 {
		t.Fatalf("got %d clocks: %+v", len(got), got)
	}
	// by the shown name without regard to case: "kitchen" before "Lenovo..."
	if got[0].Name != "kitchen" || got[0].URL != "http://10.0.0.7:8080/" || !got[0].Online {
		t.Errorf("kitchen: %+v", got[0])
	}
	if got[1].Name != "Lenovo Smart Clock 4E5F" || got[1].URL != "http://10.0.0.9/" || got[1].Online || got[1].Version != "0.53.0" {
		t.Errorf("4e5f: %+v", got[1])
	}
}

// The TXT records clockd 1.9+ sends: the kind always, the label only when
// the user set one; every record a key=value within DNS-SD's 255 bytes.
func TestPeerTXT(t *testing.T) {
	clock := peerTXT("lenovo-clock-1a2b", "Lenovo Smart Clock 1A2B", "", board.Luna)
	if want := []string{"app=clockd", "id=lenovo-clock-1a2b", "name=Lenovo Smart Clock 1A2B", "ver=" + version, "path=/", "kind=clock"}; !slices.Equal(clock, want) {
		t.Errorf("the clock without a label: %v, want %v", clock, want)
	}
	dot := peerTXT("halo-7a8b", "Echo Dot 7A8B", "Living room", board.Biscuit)
	dot3 := peerTXT("halo-7a8b", "Echo Dot 7A8B", "Living room", board.Donut)
	want := []string{"app=clockd", "id=halo-7a8b", "name=Echo Dot 7A8B", "ver=" + version, "path=/", "kind=dot", "label=Living room"}
	if !slices.Equal(dot, want) || !slices.Equal(dot3, want) {
		t.Errorf("the Dots with a label: %v and %v, want %v", dot, dot3, want)
	}
	for _, txt := range [][]string{clock, dot} {
		for _, s := range txt {
			if k, _, ok := strings.Cut(s, "="); !ok || k == "" || len(s) > 255 {
				t.Errorf("record %q is not a DNS-SD key=value within 255 bytes", s)
			}
		}
	}
}

// The record follows the saved label: peerServiceTXT reads the config every
// time, and peerTXTChanged signals runMDNS without blocking, keeping one
// signal at most (a waiting one makes the reader take the newest records
// anyway); without a channel (no web UI) it is a no-op.
func TestPeerTXTFollowsTheLabel(t *testing.T) {
	d := statusDaemon(t, board.Biscuit)
	d.name, d.friendly = "halo-7a8b", "Echo Dot 7A8B"
	if got := d.peerServiceTXT(); !slices.Contains(got, "kind=dot") || hasRecord(got, "label") {
		t.Errorf("without a label: %v", got)
	}
	d.peerTXTChanged() // nil channel: nothing blocks
	d.cfg.Update(func(c *config.Config) { c.Label = "Living room" })
	got := d.peerServiceTXT()
	if !slices.Contains(got, "label=Living room") || !slices.Contains(got, "kind=dot") {
		t.Errorf("with a label: %v", got)
	}
	d.peerTXT = make(chan struct{}, 1)
	d.peerTXTChanged()
	d.peerTXTChanged()
	if len(d.peerTXT) != 1 {
		t.Errorf("the signal queues once, got %d", len(d.peerTXT))
	}
	<-d.peerTXT
	select {
	case <-d.peerTXT:
		t.Error("nothing was left waiting")
	default:
	}
}

// Peers parse label and kind; clockd 1.8.x sends neither, and its Echo Dots
// are known by their id; a kind clockd does not know is the clock's, like
// anything not recognised. The list is ordered by the shown name (the label
// when set, else the name) without regard to case, and two of the same name
// keep the order of their ids.
func TestPeerLabelAndKind(t *testing.T) {
	p := newPeers("lenovo-clock")
	now := time.Now()
	p.add(peerEntry("10.0.0.11", "app=clockd", "id=halo-7a8b", "name=Echo Dot 7A8B", "ver=1.9.0", "kind=dot", "label=Living room"), now)
	p.add(peerEntry("10.0.0.12", "app=clockd", "id=lenovo-clock-3c4d", "name=Lenovo Smart Clock 3C4D", "ver=1.9.0", "kind=clock"), now)
	p.add(peerEntry("10.0.0.13", "app=clockd", "id=halo-1a2b", "name=Echo Dot 1A2B", "ver=1.8.1"), now) // an old Dot: no kind, no label
	p.add(peerEntry("10.0.0.14", "app=clockd", "id=lenovo-clock-7f01", "name=Lenovo Smart Clock 7F01", "ver=1.9.0", "label=office"), now)
	p.add(peerEntry("10.0.0.15", "app=clockd", "id=lenovo-clock-0002", "name=Lenovo Smart Clock 0002", "ver=1.8.1"), now) // an old clock
	p.add(peerEntry("10.0.0.16", "app=clockd", "id=halo-beef", "name=Echo Dot BEEF", "ver=1.9.0", "label=Bedroom"), now)  // a Dot without kind=: the id says
	p.add(peerEntry("10.0.0.17", "app=clockd", "id=weird", "name=Weird", "ver=1.9.0", "kind=toaster"), now)               // an unknown kind
	p.add(peerEntry("10.0.0.18", "app=clockd", "id=lenovo-clock-0001", "name=Lenovo Smart Clock 0001", "ver=1.9.0", "kind=clock", "label=bedroom"), now)
	got := p.list(now)
	var shown, kinds, labels, ids []string
	for _, x := range got {
		shown, kinds, labels, ids = append(shown, x.shown()), append(kinds, x.Kind), append(labels, x.Label), append(ids, x.ID)
	}
	if want := []string{"Bedroom", "bedroom", "Echo Dot 1A2B", "Lenovo Smart Clock 0002", "Lenovo Smart Clock 3C4D", "Living room", "office", "Weird"}; !slices.Equal(shown, want) {
		t.Errorf("order by shown name, either case: %v, want %v", shown, want)
	}
	if want := []string{"halo-beef", "lenovo-clock-0001"}; !slices.Equal(ids[:2], want) {
		t.Errorf("the same shown name keeps the order of the ids: %v, want %v", ids[:2], want)
	}
	if want := []string{kindDot, kindClock, kindDot, kindClock, kindClock, kindDot, kindClock, kindClock}; !slices.Equal(kinds, want) {
		t.Errorf("kinds: %v, want %v", kinds, want)
	}
	if want := []string{"Bedroom", "bedroom", "", "", "", "Living room", "office", ""}; !slices.Equal(labels, want) {
		t.Errorf("labels: %q, want %q", labels, want)
	}
}

// A save through the config API takes a valid label, trimmed, and tells
// runMDNS (peerTXTChanged); an invalid one is refused whole, as every
// invalid setting is, and nothing is told.
func TestLabelSave(t *testing.T) {
	r := newProfileRig(t)
	r.d.peerTXT = make(chan struct{}, 1)
	r.d.friendly = "Lenovo Smart Clock 1A2B"
	set := func(label string) error {
		c := r.b.Config()
		c.Label = label
		return r.b.ApplyConfig(c)
	}
	if err := set("  Living room  "); err != nil {
		t.Fatalf("a valid label: %v", err)
	}
	if got := r.b.Config().Label; got != "Living room" {
		t.Errorf("saved %q, want it trimmed", got)
	}
	if got := r.b.DeviceName(); got != "Living room" {
		t.Errorf("DeviceName = %q", got)
	}
	select {
	case <-r.d.peerTXT:
	default:
		t.Error("the save did not signal runMDNS")
	}
	// the file on the clock says what the API saved
	if fromDisk, err := config.Load(r.d.cfg.Path); err != nil {
		t.Fatal(err)
	} else if fromDisk.Get().Label != "Living room" {
		t.Errorf("the file: %q", fromDisk.Get().Label)
	}
	for _, bad := range []string{strings.Repeat("x", 33), "Living\nroom", "a\x01b", "a=b", "a\u202eb", "a\u200bb"} {
		err := set(bad)
		if err == nil || !strings.Contains(err.Error(), "label") {
			t.Errorf("label %q: %v, want refused as a label", bad, err)
		}
		if got := r.b.Config().Label; got != "Living room" {
			t.Errorf("label %q: the saved one changed to %q", bad, got)
		}
	}
	select {
	case <-r.d.peerTXT:
		t.Error("a refused save signalled runMDNS")
	default:
	}
	if err := set(strings.Repeat("ä", 31) + " 😀"); err == nil { // 33 runes, multibyte: still too many
		t.Error("33 runes of any kind were taken")
	}
	if err := set(strings.Repeat("ä", 30) + " 😀"); err != nil { // 32: taken
		t.Errorf("32 runes: %v", err)
	}
	if got := r.b.Config().Label; runeCount(got) != 32 {
		t.Errorf("saved %q", got)
	}
	if err := set(""); err != nil { // none again
		t.Fatal(err)
	}
	if got := r.b.DeviceName(); got != r.d.friendly {
		t.Errorf("without a label DeviceName = %q, want the friendly name %q", got, r.d.friendly)
	}
}

func runeCount(s string) int { return len([]rune(s)) }

// Load trims a stored label and drops one that is not valid (a hand-edited
// file), so nothing invalid is ever advertised.
func TestLabelLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	s, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if s.Get().Label != "" {
		t.Errorf("default label %q", s.Get().Label)
	}
	for _, c := range []struct{ raw, want string }{
		{`{"label": "  Kitchen  "}`, "Kitchen"},
		{`{"label": "a=b"}`, ""},
		{`{"label": "x\ny"}`, ""},
		{`{"label": "` + strings.Repeat("y", 40) + `"}`, ""},
		{`{"label": "Olohuone"}`, "Olohuone"},
	} {
		if err := os.WriteFile(path, []byte(c.raw), 0o600); err != nil {
			t.Fatal(err)
		}
		s, err = config.Load(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := s.Get().Label; got != c.want {
			t.Errorf("Load(%q): label %q, want %q", c.raw, got, c.want)
		}
	}
}

// ValidLabel: the length in runes, control and format characters, "=".
func TestValidLabel(t *testing.T) {
	for _, c := range []struct {
		s    string
		want bool
	}{
		{"", true}, {"Living room", true}, {"Olohuone", true}, {"Kitchen 2", true}, {"Makuuhuone 😀", true},
		{strings.Repeat("x", 32), true}, {strings.Repeat("x", 33), false}, {strings.Repeat("😀", 33), false},
		{"a=b", false}, {"=", false}, {"a\nb", false}, {"a\tb", false}, {"a\x00b", false}, {"a\x7fb", false}, {"a\u202eb", false}, {"a\u200bb", false}, {"a\ufeffb", false},
	} {
		err := config.ValidLabel(c.s)
		if (err == nil) != c.want {
			t.Errorf("ValidLabel(%q) = %v, want ok=%v", c.s, err, c.want)
		}
	}
}

// /api/clocks: self and the peers carry exactly id, name, version, url,
// self, online, label and kind; self's label is the saved one and its kind
// the board's. DeviceName is the label, else the friendly name.
func TestClocksJSON(t *testing.T) {
	for _, k := range []board.Kind{board.Luna, board.Biscuit, board.Donut} {
		d := statusDaemon(t, k)
		kind := kindClock
		d.name, d.friendly = "lenovo-clock-1a2b", "Lenovo Smart Clock 1A2B"
		if k != board.Luna {
			kind = kindDot
			d.name, d.friendly = "halo-7a8b", "Echo Dot 7A8B"
		}
		d.peers = newPeers(d.name)
		d.peers.add(peerEntry("10.0.0.11", "app=clockd", "id=halo-1a2b", "name=Echo Dot 1A2B", "ver=1.8.1"), time.Now())
		b := &webBackend{d: d}
		if name := b.DeviceName(); name != d.friendly {
			t.Errorf("%v: DeviceName without a label = %q, want the friendly name", k, name)
		}
		d.cfg.Update(func(c *config.Config) { c.Label = "Living room" })
		if name := b.DeviceName(); name != "Living room" {
			t.Errorf("%v: DeviceName with a label = %q", k, name)
		}
		data, err := json.Marshal(b.Clocks())
		if err != nil {
			t.Fatal(err)
		}
		var list []map[string]any
		if err := json.Unmarshal(data, &list); err != nil {
			t.Fatal(err)
		}
		if len(list) != 2 {
			t.Fatalf("%v: %s", k, data)
		}
		want := []map[string]any{
			{"id": d.name, "name": d.friendly, "version": version, "url": "", "self": true, "online": true, "label": "Living room", "kind": kind},
			{"id": "halo-1a2b", "name": "Echo Dot 1A2B", "version": "1.8.1", "url": "http://10.0.0.11/", "self": false, "online": true, "label": "", "kind": kindDot},
		}
		for i := range want {
			got := list[i]
			if len(got) != len(want[i]) {
				t.Errorf("%v: clocks[%d] has %d keys, want %d (%s)", k, i, len(got), len(want[i]), data)
			}
			for key, w := range want[i] {
				if got[key] != w {
					t.Errorf("%v: clocks[%d].%s = %v, want %v (%s)", k, i, key, got[key], w, data)
				}
			}
		}
	}
}
