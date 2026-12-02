package main

// Wake words from Home Assistant's config/custom_wake_words folder.
//
// Home Assistant (2025.11+) lists the microWakeWord models in that folder in
// every voice configuration request, with the .tflite's size and SHA-256 and
// the URL of the .json on its own web server (an unauthenticated static path).
// clockd advertises each offer at once, downloads it in the background,
// checks it like an upload and installs it; a changed hash replaces the
// installed copy. Models Home Assistant stops offering stay (an empty offer
// can't be told apart from a Home Assistant without the feature).
//
// Trust: the hash and size arrive over the encrypted ESPHome API, so they,
// not TLS, vouch for the model file. The download skips certificate checks
// (self-signed, IP addresses and an old CA bundle all work); nothing secret is
// sent. The .json is the only unhashed part: its numbers are held to sane
// ranges and its file name is ignored.

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"lenovo-satellite/internal/wake"
)

const maxHAManifestBytes = 64 << 10

type haWakeWords struct {
	mu      sync.Mutex
	busy    map[string]bool   // id -> downloading
	failed  map[string]string // id+hash -> why (not retried)
	skipped map[string]bool   // id+hash already logged as unusable
	wanted  []string          // HA's pick, waiting for a download
	sem     chan struct{}     // one download and model check at a time
	client  *http.Client      // tests swap it; else made once (haHTTP)
	once    sync.Once
}

func offerKey(w esphome.ExternalWakeWord) string { return w.ID + "@" + strings.ToLower(w.Hash) }

// usableOffer reports why an offer can't be used ("" = usable).
func usableOffer(w esphome.ExternalWakeWord) string {
	switch {
	case w.ModelType != "micro":
		return "not a microWakeWord model (" + w.ModelType + ")"
	case !modelID.MatchString(w.ID) || w.ID == "stop":
		return "unusable name " + w.ID
	case len(w.Hash) != 64 || w.Size == 0 || w.Size > maxModelBytes:
		return "no usable hash or size"
	}
	if _, err := haManifestURL(w.URL); err != nil {
		return err.Error()
	}
	return ""
}

func haManifestURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || !strings.HasSuffix(u.Path, ".json") {
		return nil, fmt.Errorf("bad model URL %q", raw)
	}
	return u, nil
}

// onHAWakeWords runs when Home Assistant asks for the voice configuration. It
// returns the offers to advertise on top of the installed models and starts
// downloads for new or changed ones.
func (d *daemon) onHAWakeWords(offered []esphome.ExternalWakeWord) []esphome.WakeWord {
	installed := map[string]wake.Model{}
	for _, m := range d.models() {
		installed[m.ID] = m
	}
	h := &d.haWake
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.busy == nil {
		h.busy, h.failed, h.skipped = map[string]bool{}, map[string]string{}, map[string]bool{}
		h.sem = make(chan struct{}, 1)
	}
	if len(offered) > 0 {
		d.log.Info("Home Assistant offers wake words", "count", len(offered))
	}
	var adopt []esphome.WakeWord
	for _, w := range offered {
		key := offerKey(w)
		if why := usableOffer(w); why != "" {
			if !h.skipped[key] {
				h.skipped[key] = true
				d.log.Info("HA wake word skipped", "id", w.ID, "why", why)
			}
			continue
		}
		m, have := installed[w.ID]
		switch {
		case have && !m.HA:
			if !h.skipped[key] {
				h.skipped[key] = true
				d.log.Info("HA wake word skipped", "id", w.ID, "why", "the clock has its own model by that name")
			}
			continue
		case have && strings.EqualFold(m.SHA256, w.Hash):
			continue // up to date; advertised as installed
		case h.failed[key] != "":
			continue // this version didn't work here; not advertised
		}
		if !have {
			adopt = append(adopt, esphome.WakeWord{ID: w.ID, Phrase: w.Phrase, TrainedLanguages: w.TrainedLanguages})
		}
		if !h.busy[w.ID] {
			h.busy[w.ID] = true
			go d.haFetch(w, have)
		}
	}
	return adopt
}

// haWantWakeWords takes Home Assistant's pick. Words still downloading wait
// (the pick is applied when they land); it returns the ids to apply now, or
// nil to keep the current words meanwhile.
func (d *daemon) haWantWakeWords(ids []string) []string {
	installed := map[string]bool{}
	for _, m := range d.models() {
		installed[m.ID] = true
	}
	h := &d.haWake
	h.mu.Lock()
	defer h.mu.Unlock()
	var now, waiting []string
	for _, id := range ids {
		switch {
		case installed[id]:
			now = append(now, id)
		case h.busy[id]:
			waiting = append(waiting, id)
		}
	}
	if len(waiting) == 0 {
		h.wanted = nil
		return ids
	}
	h.wanted = slices.Clone(ids)
	d.log.Info("wake word waits for its download from Home Assistant", "ids", waiting)
	return now
}

func (d *daemon) haFetch(w esphome.ExternalWakeWord, replace bool) {
	h := &d.haWake
	h.sem <- struct{}{}
	err := d.haInstall(w, replace)
	<-h.sem

	h.mu.Lock()
	delete(h.busy, w.ID)
	if err != nil {
		h.failed[offerKey(w)] = err.Error()
	}
	var apply []string
	if h.wanted != nil {
		waiting := false
		for _, id := range h.wanted {
			waiting = waiting || h.busy[id]
		}
		if !waiting {
			apply, h.wanted = h.wanted, nil
		}
	}
	h.mu.Unlock()

	if err != nil {
		d.log.Warn("HA wake word not installed", "id", w.ID, "phrase", w.Phrase, "err", err)
	}
	if apply != nil {
		var ok []string
		for _, id := range apply {
			if slices.ContainsFunc(d.models(), func(m wake.Model) bool { return m.ID == id }) {
				ok = append(ok, id)
			}
		}
		if len(ok) > 0 {
			d.applyWakeWordsFromHA(ok)
		}
	}
}

// haHTTP is the download client. Made once: a client (with its transport)
// per download left the keep-alive connection, with its goroutines and
// socket, behind until Home Assistant hung up, one set per model.
func (d *daemon) haHTTP() *http.Client {
	h := &d.haWake
	h.once.Do(func() {
		if h.client != nil {
			return
		}
		h.client = &http.Client{
			Timeout: 30 * time.Second,
			Transport: &http.Transport{
				Proxy:           nil,
				IdleConnTimeout: time.Minute,
				// the hash from the encrypted API vouches for the file (see the top)
				TLSClientConfig: &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12},
			},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	})
	return h.client
}

func haGet(ctx context.Context, c *http.Client, u string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s answered %s", req.URL.Redacted(), resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err == nil && int64(len(b)) > limit {
		err = fmt.Errorf("%s is larger than %d bytes", req.URL.Redacted(), limit)
	}
	return b, err
}

// haInstall downloads, verifies and installs one offer.
func (d *daemon) haInstall(w esphome.ExternalWakeWord, replace bool) error {
	mu, err := haManifestURL(w.URL)
	if err != nil {
		return err
	}
	// Home Assistant hashes <id>.tflite next to the .json, whatever the
	// manifest's "model" says
	tu := *mu
	tu.Path = strings.TrimSuffix(mu.Path, ".json") + ".tflite"
	tu.RawPath = ""
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	c := d.haHTTP()
	man, err := haGet(ctx, c, mu.String(), maxHAManifestBytes)
	if err != nil {
		return err
	}
	tfl, err := haGet(ctx, c, tu.String(), maxModelBytes)
	if err != nil {
		return err
	}
	if uint32(len(tfl)) != w.Size {
		return fmt.Errorf("the model is %d bytes; Home Assistant said %d", len(tfl), w.Size)
	}
	sum := sha256.Sum256(tfl)
	if got := hex.EncodeToString(sum[:]); !strings.EqualFold(got, w.Hash) {
		return errors.New("the model's SHA-256 does not match what Home Assistant said")
	}
	// HA only requires type and wake_word; the model file name is ours
	var raw map[string]any
	if err := json.Unmarshal(man, &raw); err != nil {
		return fmt.Errorf("not a wake word manifest: %w", err)
	}
	raw["model"] = w.ID + ".tflite"
	man, _ = json.Marshal(raw)
	_, err = d.storeModel(w.ID, man, tfl, modelOrigin{
		source: mu.Redacted(), phrase: w.Phrase, ha: true, sha256: strings.ToLower(w.Hash),
		replace: replace, check: haSaneManifest,
	})
	return err
}

// haSaneManifest bounds the unhashed numbers: a tampered .json could
// otherwise make the word fire on anything.
func haSaneManifest(m wake.Model) error {
	switch {
	case m.Cutoff < 0.5 || m.Cutoff >= 1:
		return fmt.Errorf("probability_cutoff %.3f is outside 0.5-0.999", m.Cutoff)
	case m.Window < 0 || m.Window > 100:
		return fmt.Errorf("sliding_window_size %d is outside 0-100", m.Window)
	case m.StepMs < 0 || m.StepMs > 50:
		return fmt.Errorf("feature_step_size %d is outside 0-50", m.StepMs)
	}
	return nil
}
