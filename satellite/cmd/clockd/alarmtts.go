package main

// Alarm speech: a text spoken once by Home Assistant and kept on the clock
// (TODO "Alarm audio profiles", step 3). The web UI posts a text, a TTS
// entity and an optional voice and language (POST /api/sounds/tts); clockd
// asks Home Assistant for the clip (internal/haapi Speech) and stores it as
// an uploaded sound (alarmsound.go: the same directory, budget, transcoder,
// content-hash id and sidecar), so an alarm picks it like any upload
// ("upload:<id>", played over the music by the speech layer) and it rings
// without Home Assistant or the cloud.
//
// The sidecar says it is speech and what was said: kind "tts", text, engine,
// voice, language; and its role, "message" (a spoken text; changeable like
// any sound's). The same text, engine, voice and language again is the
// stored clip and Home Assistant is not asked (the lookup is by those
// fields; the id stays the content hash). A changed text, voice, language or
// engine is simply another clip: the old one stays until deleted (refused
// while an alarm uses it; the UI offers to replace, after the alarm
// switched). Nothing here runs at ring time or periodically: Home Assistant
// is contacted only by that POST.
//
// Format: the store takes MP3, FLAC and WAV. Most engines give MP3. One
// that answers Ogg, MP4 or something else is asked once more for MP3 (the
// option preferred_format, which many engines take and some refuse), and a
// clip that still can't be stored is refused naming the format (415).
//
// Errors: the refusals of an upload (busy 409, budget 413, not audio 415)
// and, wrapping haapi.ErrRefused (502), everything on Home Assistant's
// side: unreachable, a refusal with its text, an answer over 20 MB or one
// that breaks off. haapi.ErrNotConfigured is 503. The text is checked
// here (400).
//
// Flash writes: per render one file and one sidecar, like an upload;
// nothing periodic.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"lenovo-satellite/internal/haapi"
	"lenovo-satellite/internal/output"
	"lenovo-satellite/internal/web"
)

const (
	speechTextMax = 300 // runes of text
	speechNameMax = 60  // runes of the text kept as the clip's display name
)

var (
	speechMaxAudio = int64(20) << 20  // the most of Home Assistant's answer that is read
	speechTimeout  = 30 * time.Second // a render's whole budget (Home Assistant twice at most)
)

// speechInfo is what a clip says: the request, and what its sidecar keeps.
type speechInfo struct {
	text     string
	engine   string // the TTS entity ("tts.piper")
	voice    string // "" = the engine's default
	language string // "" = the engine's default
}

var speechEngine = regexp.MustCompile(`^tts\.[a-z0-9_]+$`)
var speechLanguage = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]*$`)

// check is what the web UI may ask for: text of 1-300 printable runes
// (whitespace folded), a TTS entity, an optional voice (at most 100
// printable runes) and an optional language ("en-US"). The fields are
// normalised in place; a plain error is a bad request (400).
func (s *speechInfo) check() error {
	for _, f := range []struct {
		what, v string
	}{
		{"text", s.text}, {"voice", s.voice}, {"language", s.language},
	} {
		if strings.ContainsFunc(f.v, func(r rune) bool { return !unicode.IsPrint(r) }) {
			return fmt.Errorf("the %s has a character the clock can't say (%q)", f.what, firstUnprintable(f.v))
		}
	}
	s.text = strings.Join(strings.Fields(s.text), " ")
	switch n := utf8.RuneCountInString(s.text); {
	case n == 0:
		return errors.New("the text is empty")
	case n > speechTextMax:
		return fmt.Errorf("the text is %d characters, at most %d", n, speechTextMax)
	}
	s.engine = strings.ToLower(strings.TrimSpace(s.engine))
	if !speechEngine.MatchString(s.engine) {
		return fmt.Errorf("the engine must be a TTS entity such as \"tts.piper\" (got %q)", s.engine)
	}
	s.voice, s.language = strings.TrimSpace(s.voice), strings.TrimSpace(s.language)
	if utf8.RuneCountInString(s.voice) > 100 {
		return errors.New("the voice is too long")
	}
	if s.language != "" && !speechLanguage.MatchString(s.language) {
		return fmt.Errorf("the language must look like \"en-US\" or \"de\" (got %q)", s.language)
	}
	return nil
}

func firstUnprintable(s string) string {
	for _, r := range s {
		if !unicode.IsPrint(r) {
			return string(r)
		}
	}
	return ""
}

// speechName is the clip's display name: the text cut to speechNameMax
// runes with an ellipsis (the entry keeps the whole text).
func speechName(text string) string {
	if n := []rune(text); len(n) > speechNameMax {
		return string(n[:speechNameMax-1]) + "…"
	}
	return text
}

// sidecar is the stored sound's sidecar (a clip's says what it says, and
// that it is a message).
func (u *soundUpload) sidecar() sidecar {
	s := sidecar{Name: u.name, Size: u.size, Bytes: u.bytes, Created: u.created.Unix(), Role: u.role}
	if u.tts != nil {
		s.Kind, s.Text, s.Engine, s.Voice, s.Language = "tts", u.tts.text, u.tts.engine, u.tts.voice, u.tts.language
	}
	return s
}

// speech is what a clip's sidecar says it says (nil for an uploaded file's).
func (s sidecar) speech() *speechInfo {
	if s.Kind != "tts" || s.Text == "" {
		return nil
	}
	return &speechInfo{text: s.Text, engine: s.Engine, voice: s.Voice, language: s.Language}
}

// render stores the clip of req and answers its entry. ha is Home
// Assistant's REST client (nil, or not set up: haapi.ErrNotConfigured,
// unless the clip is already stored). One at a time with the uploads
// (errUploadBusy).
func (c *alarmCopies) render(ctx context.Context, ha *haapi.Manager, req speechInfo) (map[string]any, error) {
	if c == nil {
		return nil, errors.New("no state directory for sounds")
	}
	if err := c.load(); err != nil {
		return nil, err
	}
	if u := c.speech(req); u != nil { // said before: that clip is the sound
		return c.entry(u), nil
	}
	if ha == nil || !ha.Configured() {
		return nil, haapi.ErrNotConfigured
	}
	ctx, cancel := context.WithTimeout(ctx, speechTimeout)
	defer cancel()
	c.mu.Lock()
	if c.uploading != nil {
		c.mu.Unlock()
		return nil, errUploadBusy
	}
	c.uploading = &soundUpload{}
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.uploading = nil
		c.mu.Unlock()
	}()

	started := time.Now()
	a, err := c.fetch(ctx, ha, req)
	if err != nil {
		c.log.Warn("alarm speech: Home Assistant gave no clip", "engine", req.engine, "voice", req.voice, "err", err)
		return nil, err
	}
	defer a.close()
	u, err := c.receive(speechName(req.text), roleMessage, a.r, a.size, &req)
	if err != nil {
		if errors.Is(err, errShortBody) {
			err = fmt.Errorf("%w: %v", haapi.ErrRefused, err)
		}
		c.log.Warn("alarm speech: not stored", "engine", req.engine, "voice", req.voice, "err", err)
		return nil, err
	}
	// the same audio as a clip said with other words or voice: it says this
	// now (the id, and what an alarm rings, are the same). A new record
	// swapped in under the lock: the old one stays as it was for readers.
	c.mu.Lock()
	same := u.tts != nil && *u.tts != req
	if same {
		nu := *u
		nu.tts, nu.name = &req, speechName(req.text)
		u = &nu
	}
	c.mu.Unlock()
	if same {
		if err := writeSidecar(c.dir, u.id, u.sidecar()); err != nil {
			c.log.Warn("alarm speech: the sidecar was not updated", "id", u.id, "err", err)
		} else {
			c.mu.Lock()
			c.uploads[u.id] = u
			c.mu.Unlock()
		}
	}
	c.log.Info("alarm speech: stored", "engine", req.engine, "voice", req.voice, "id", u.id, "bytes", u.bytes,
		"took", time.Since(started).Round(time.Millisecond))
	return c.entry(u), nil
}

// speech is the stored clip for exactly this request, if there is one.
func (c *alarmCopies) speech(req speechInfo) *soundUpload {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, u := range c.uploads {
		if u.tts != nil && *u.tts == req {
			return u
		}
	}
	return nil
}

// entry is a stored sound's entry for the API (its users and length read
// after the lock).
func (c *alarmCopies) entry(u *soundUpload) map[string]any {
	seconds := soundSeconds(filepath.Join(c.dir, u.id+u.ext))
	c.mu.Lock()
	defer c.mu.Unlock()
	times, profiles := c.usedByLocked(u.id)
	return soundEntry(u, times, profiles, seconds)
}

// speechAudio is Home Assistant's audio for the store: the stream (its head
// back in front), the declared length and what closes it.
type speechAudio struct {
	r    io.Reader
	size int64
	body io.Closer
}

func (a *speechAudio) close() { _ = a.body.Close() }

// fetch asks Home Assistant for the clip: where it is (TTSURL), then its
// audio (Audio). The head is read to tell the format: what the store can't
// take is asked for once more as MP3, and still not that, refused with the
// format named (errNotAudio). Errors on Home Assistant's side wrap
// haapi.ErrRefused; a second ask that fails reports the first answer's
// format, which is what the user can fix.
func (c *alarmCopies) fetch(ctx context.Context, ha *haapi.Manager, req speechInfo) (*speechAudio, error) {
	var refused error // the first answer, when it can't be stored
	for ask := 0; ; ask++ {
		s := haapi.Speech{Engine: req.engine, Message: req.text, Language: req.language, Voice: req.voice, MP3: ask > 0}
		path, err := ha.TTSURL(ctx, s)
		if err != nil {
			if refused != nil {
				c.log.Warn("alarm speech: asking for MP3 failed", "engine", req.engine, "err", err)
				return nil, refused
			}
			return nil, err
		}
		body, size, err := ha.Audio(ctx, path, speechMaxAudio)
		if err != nil {
			if refused != nil {
				c.log.Warn("alarm speech: asking for MP3 failed", "engine", req.engine, "err", err)
				return nil, refused
			}
			return nil, err
		}
		head := make([]byte, soundHead)
		n, err := io.ReadFull(body, head)
		if err != nil && err != io.ErrUnexpectedEOF {
			body.Close()
			if refused != nil {
				c.log.Warn("alarm speech: asking for MP3 failed", "engine", req.engine, "err", err)
				return nil, refused
			}
			if !errors.Is(err, haapi.ErrRefused) { // Audio marks its read errors; anything else too here
				err = fmt.Errorf("%w: %v", haapi.ErrRefused, err)
			}
			return nil, err
		}
		head = head[:n]
		if output.Kind(head) != "" {
			return &speechAudio{r: io.MultiReader(bytes.NewReader(head), body), size: size, body: body}, nil
		}
		body.Close()
		if refused == nil {
			refused = fmt.Errorf("%w: %s gives %s, which the clock can't store; pick a TTS entity that gives MP3, WAV or FLAC (many take the option {\"preferred_format\": \"mp3\"})",
				errNotAudio, req.engine, formatName(head))
			c.log.Info("alarm speech: not a format the clock stores, asking for MP3", "engine", req.engine, "format", formatName(head))
			continue
		}
		return nil, refused
	}
}

// formatName is what an answer the store can't take looks like, by its
// first bytes (for the error).
func formatName(head []byte) string {
	switch {
	case len(head) == 0:
		return "nothing"
	case bytes.HasPrefix(head, []byte("OggS")):
		return "Ogg (Vorbis or Opus)"
	case len(head) >= 8 && string(head[4:8]) == "ftyp":
		return "MP4 (AAC)"
	case len(head) >= 2 && head[0] == 0xFF && head[1]&0xF6 == 0xF0:
		return "AAC"
	case bytes.HasPrefix(head, []byte("RIFF")):
		return "a RIFF file that is not WAV"
	case bytes.HasPrefix(head, []byte("\x89PNG")):
		return "a PNG image"
	case bytes.HasPrefix(head, []byte("\xFF\xD8\xFF")):
		return "a JPEG image"
	}
	printable := 0
	for _, r := range string(head) {
		if unicode.IsPrint(r) || r == '\n' || r == '\r' || r == '	' {
			printable++
		}
	}
	if printable*10 >= len(head)*9 {
		return "text (" + headPreview(head) + ")"
	}
	return "data (" + headPreview(head) + ")"
}

// ---- the web API ----

// SoundTTS is POST /api/sounds/tts: the text is checked (400), rendered
// and stored; Home Assistant's refusals come back as 502, the rest as an
// upload's (soundStatus).
func (b *webBackend) SoundTTS(ctx context.Context, r web.TTSRequest) (map[string]any, error) {
	req := speechInfo{text: r.Text, engine: r.Engine, voice: r.Voice, language: r.Language}
	if err := req.check(); err != nil {
		return nil, err
	}
	m, err := b.d.alarms.copies.render(ctx, b.ha, req)
	if errors.Is(err, haapi.ErrRefused) {
		err = &web.StatusError{Code: http.StatusBadGateway, Err: err}
	}
	return m, soundStatus(err)
}

// TTSEngines is GET /api/sounds/tts/engines: the TTS entities of Home
// Assistant, by name. 503 without the API.
func (b *webBackend) TTSEngines(ctx context.Context) ([]web.TTSEngine, error) {
	if b.ha == nil || !b.ha.Configured() {
		return nil, haapi.ErrNotConfigured
	}
	list, err := b.ha.Entities(ctx, "tts")
	if err != nil {
		return nil, err
	}
	engines := []web.TTSEngine{}
	for _, e := range list {
		engines = append(engines, web.TTSEngine{EntityID: e.ID, Name: e.Name})
	}
	return engines, nil
}
