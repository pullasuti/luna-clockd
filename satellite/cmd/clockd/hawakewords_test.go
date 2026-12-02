package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"lenovo-satellite/internal/wake"
)

// fakeHA serves files like Home Assistant's /api/esphome/wake_words/ over
// HTTPS with a self-signed certificate.
type fakeHA struct {
	mu    sync.Mutex
	files map[string][]byte
	gate  chan struct{} // when set, .tflite requests wait for it
	srv   *httptest.Server
}

func newFakeHA(t *testing.T) *fakeHA {
	f := &fakeHA{files: map[string][]byte{}}
	f.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		b, ok := f.files[strings.TrimPrefix(r.URL.Path, "/api/esphome/wake_words/")]
		gate := f.gate
		f.mu.Unlock()
		if gate != nil && strings.HasSuffix(r.URL.Path, ".tflite") {
			<-gate
		}
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write(b)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeHA) put(name string, b []byte) {
	f.mu.Lock()
	f.files[name] = b
	f.mu.Unlock()
}

// offer builds what Home Assistant sends for id, from the files it serves.
func (f *fakeHA) offer(id, phrase string) esphome.ExternalWakeWord {
	f.mu.Lock()
	tfl := f.files[id+".tflite"]
	f.mu.Unlock()
	sum := sha256.Sum256(tfl)
	return esphome.ExternalWakeWord{ID: id, Phrase: phrase, TrainedLanguages: []string{"en"}, ModelType: "micro",
		Size: uint32(len(tfl)), Hash: hex.EncodeToString(sum[:]), URL: f.srv.URL + "/api/esphome/wake_words/" + id + ".json"}
}

// TestHAClientReused: the download client is made once and its keep-alive
// connection is reused. A client per download (the old way) left every
// connection open, with its goroutines and socket, until Home Assistant hung up.
func TestHAClientReused(t *testing.T) {
	var conns atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("hello"))
	}))
	srv.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			conns.Add(1)
		}
	}
	srv.Start()
	t.Cleanup(srv.Close)

	d := &daemon{log: slog.New(slog.DiscardHandler)}
	c := d.haHTTP()
	if d.haHTTP() != c {
		t.Fatal("a new client per call")
	}
	ctx := context.Background()
	for range 5 {
		if _, err := haGet(ctx, c, srv.URL+"/model.tflite", 1<<10); err != nil {
			t.Fatal(err)
		}
	}
	if n := conns.Load(); n != 1 {
		t.Fatalf("%d connections for 5 downloads, want 1 (reused)", n)
	}
	// a test may still swap the client
	other := &http.Client{}
	d2 := &daemon{log: d.log}
	d2.haWake.client = other
	if d2.haHTTP() != other {
		t.Fatal("the swapped client is not used")
	}
}

func waitHAIdle(t *testing.T, d *daemon) {
	t.Helper()
	for i := 0; i < 500; i++ {
		d.haWake.mu.Lock()
		n := len(d.haWake.busy)
		d.haWake.mu.Unlock()
		if n == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("downloads did not finish")
}

// waitActive waits until ids are the active wake words. A pick that waited
// for its download is applied after the download, outside haWake.mu: busy
// is empty a moment before the detectors are rebuilt, so waitHAIdle alone
// doesn't cover it.
func waitActive(t *testing.T, d *daemon, want ...string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
		if slices.Equal(d.activeWakeIDs(), want) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("active %v, want %v", d.activeWakeIDs(), want)
}

func findModel(d *daemon, id string) (wake.Model, bool) {
	for _, m := range d.models() {
		if m.ID == id {
			return m, true
		}
	}
	return wake.Model{}, false
}

func TestHAWakeWords(t *testing.T) {
	jman, err1 := os.ReadFile("../../models/hey_jarvis.json")
	jtfl, err2 := os.ReadFile("../../models/hey_jarvis.tflite")
	ntfl, err3 := os.ReadFile("../../models/okay_nabu.tflite")
	if err1 != nil || err2 != nil || err3 != nil {
		t.Skip("no models in ../../models")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "base.tflite"), jtfl, 0o600); err != nil {
		t.Fatal(err)
	}
	d := &daemon{log: slog.New(slog.DiscardHandler), modelsDir: dir}
	d.allModels = []wake.Model{{ID: "base", Phrase: "Base", Cutoff: 0.97, Window: 5, StepMs: 10, Path: filepath.Join(dir, "base.tflite")}}
	if err := d.setActiveWakeWords([]string{"base"}); err != nil {
		t.Fatal(err)
	}
	ha := newFakeHA(t) // d uses its real client: it must cope with the self-signed certificate

	// HA's json names another model file and lacks nothing else; ours is <id>.tflite
	ha.put("hey_godzilla.json", []byte(strings.Replace(string(jman), `"hey_jarvis.tflite"`, `"elsewhere.tflite"`, 1)))
	ha.put("hey_godzilla.tflite", jtfl)
	// size and hash promise another file than the one served
	ha.put("tampered.json", jman)
	ha.put("tampered.tflite", jtfl)
	// a cutoff that would fire on anything
	ha.put("loose.json", []byte(strings.Replace(string(jman), `"probability_cutoff": 0.97`, `"probability_cutoff": 0.05`, 1)))
	ha.put("loose.tflite", jtfl)
	ha.put("base.json", jman)
	ha.put("base.tflite", ntfl)

	tampered := ha.offer("tampered", "Tampered")
	tampered.Hash = strings.Repeat("ab", 32)
	offers := []esphome.ExternalWakeWord{
		ha.offer("hey_godzilla", "Hey Godzilla"),
		tampered,
		ha.offer("loose", "Loose"),
		ha.offer("base", "Clash"),                       // the clock has its own "base"
		{ID: "oww", ModelType: "openWakeWord", Size: 1}, // not micro
	}
	adopt := d.onHAWakeWords(offers)
	var ids []string
	for _, w := range adopt {
		ids = append(ids, w.ID+"="+w.Phrase)
	}
	if want := []string{"hey_godzilla=Hey Godzilla", "tampered=Tampered", "loose=Loose"}; !slices.Equal(ids, want) {
		t.Fatalf("advertised %v, want %v", ids, want)
	}
	waitHAIdle(t, d)

	m, ok := findModel(d, "hey_godzilla")
	if !ok || !m.HA || m.Phrase != "Hey Godzilla" || m.SHA256 != offers[0].Hash {
		t.Fatalf("hey_godzilla: %+v %v", m, ok)
	}
	for _, id := range []string{"tampered", "loose"} {
		if _, ok := findModel(d, id); ok {
			t.Errorf("%s was installed", id)
		}
		if left, _ := filepath.Glob(filepath.Join(dir, "*"+id+"*")); len(left) > 0 {
			t.Errorf("%s left files: %v", id, left)
		}
	}
	for i, want := range map[int]string{1: "SHA-256", 2: "probability_cutoff"} {
		if why := d.haWake.failed[offerKey(offers[i])]; !strings.Contains(why, want) {
			t.Errorf("%s refused for %q, want %q", offers[i].ID, why, want)
		}
	}
	if b, _ := findModel(d, "base"); b.HA || b.Path != filepath.Join(dir, "base.tflite") {
		t.Errorf("the clock's own base was touched: %+v", b)
	}
	// survives a restart
	got, err := wake.LoadDir(dir)
	if err != nil || len(got) != 1 || !got[0].HA || got[0].SHA256 != offers[0].Hash || got[0].Phrase != "Hey Godzilla" {
		t.Fatalf("reload: %+v %v", got, err)
	}

	// next request: installed and failed ones are not advertised or fetched again
	if adopt := d.onHAWakeWords(offers); len(adopt) != 0 {
		t.Errorf("advertised again: %+v", adopt)
	}
	d.haWake.mu.Lock()
	busy := len(d.haWake.busy)
	d.haWake.mu.Unlock()
	if busy != 0 {
		t.Error("fetched an installed or failed model again")
	}

	// HA picks the word while it is active elsewhere: then the file changes in
	// HA's folder, and the running detector gets the new version
	d.applyWakeWordsFromHA(d.haWantWakeWords([]string{"hey_godzilla"}))
	if a := d.activeWakeIDs(); !slices.Equal(a, []string{"hey_godzilla"}) {
		t.Fatalf("active %v", a)
	}
	oldDet := d.detectors[0]
	ha.put("hey_godzilla.tflite", ntfl)
	newer := ha.offer("hey_godzilla", "Hey Godzilla")
	if adopt := d.onHAWakeWords([]esphome.ExternalWakeWord{newer}); len(adopt) != 0 {
		t.Errorf("a replacement was advertised twice: %+v", adopt)
	}
	waitHAIdle(t, d)
	if m, _ := findModel(d, "hey_godzilla"); m.SHA256 != newer.Hash {
		t.Errorf("not replaced: %+v", m)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "hey_godzilla.tflite")); !slices.Equal(b, ntfl) {
		t.Error("model file not replaced")
	}
	if d.detectors[0] == oldDet {
		t.Error("the active detector kept the old model")
	}

	// HA picks a word that is still downloading: the current word stays until it lands
	ha.put("hey_mothra.json", jman)
	ha.put("hey_mothra.tflite", jtfl)
	gate := make(chan struct{})
	ha.mu.Lock()
	ha.gate = gate
	ha.mu.Unlock()
	d.onHAWakeWords([]esphome.ExternalWakeWord{ha.offer("hey_mothra", "Hey Mothra")})
	if now := d.haWantWakeWords([]string{"hey_mothra"}); len(now) != 0 {
		t.Errorf("applied before the download: %v", now)
	}
	if a := d.activeWakeIDs(); !slices.Equal(a, []string{"hey_godzilla"}) {
		t.Errorf("active meanwhile %v", a)
	}
	close(gate)
	waitHAIdle(t, d)
	waitActive(t, d, "hey_mothra")
}

func TestUsableOffer(t *testing.T) {
	ok := esphome.ExternalWakeWord{ID: "hey_x", ModelType: "micro", Size: 1000, Hash: strings.Repeat("a", 64),
		URL: "https://10.0.0.5:8123/api/esphome/wake_words/hey_x.json"}
	if why := usableOffer(ok); why != "" {
		t.Fatal(why)
	}
	for name, mod := range map[string]func(*esphome.ExternalWakeWord){
		"type":     func(w *esphome.ExternalWakeWord) { w.ModelType = "openWakeWord" },
		"stop":     func(w *esphome.ExternalWakeWord) { w.ID = "stop" },
		"name":     func(w *esphome.ExternalWakeWord) { w.ID = "../x" },
		"hash":     func(w *esphome.ExternalWakeWord) { w.Hash = "abc" },
		"size":     func(w *esphome.ExternalWakeWord) { w.Size = maxModelBytes + 1 },
		"scheme":   func(w *esphome.ExternalWakeWord) { w.URL = "file:///etc/x.json" },
		"not json": func(w *esphome.ExternalWakeWord) { w.URL = "http://ha/x.tflite" },
	} {
		w := ok
		mod(&w)
		if usableOffer(w) == "" {
			t.Errorf("%s: accepted", name)
		}
	}
}
