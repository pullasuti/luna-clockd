package haapi

// Speech, once, for the alarm speech cache (cmd/clockd alarmtts.go): the
// web UI renders a text, clockd asks Home Assistant where the spoken clip is
// (POST /api/tts_get_url) and reads it from this Home Assistant (GET
// /api/tts_proxy/<file>). Both go through client(), so the token handling,
// the certificate pinning and the no-redirect rule are those of every other
// call; nothing here logs the token, and whatever Home Assistant's answers
// contribute to an error text is shortened and has the token removed. A
// stored clip rings without Home Assistant, so these calls happen only on a
// render, never at ring time or periodically.
//
// Errors from Home Assistant's side (unreachable, a refusal, an answer that
// can't be used) wrap ErrRefused; the speech routes answer 502 for them.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"unicode"
)

// ErrNotConfigured: no URL or token; the speech routes answer 503 with it.
var ErrNotConfigured = errors.New("Home Assistant API not set up: add a token in Home Assistant › API")

// ErrRefused marks every error that is Home Assistant's side: it could not
// be reached, refused, or gave an answer that can't be used.
var ErrRefused = errors.New("Home Assistant")

// ErrAnswerTooLarge: Audio's body went past the limit the caller set.
var ErrAnswerTooLarge = errors.New("it is over")

// Speech is what to say and how (tts_get_url): Engine is the TTS entity
// ("tts.piper"), Language and Voice "" for the engine's defaults. MP3 asks
// the engine for MP3 (the option "preferred_format"): many engines take it,
// some refuse options they don't know, so it is asked for only when needed.
type Speech struct {
	Engine   string
	Message  string
	Language string
	Voice    string
	MP3      bool
}

// ttsGetURL is what POST /api/tts_get_url takes.
type ttsGetURL struct {
	EngineID string         `json:"engine_id"`
	Message  string         `json:"message"`
	Language string         `json:"language,omitempty"`
	Options  map[string]any `json:"options,omitempty"`
}

func (s Speech) request() ttsGetURL {
	r := ttsGetURL{EngineID: s.Engine, Message: s.Message, Language: s.Language}
	if s.Voice != "" || s.MP3 {
		r.Options = map[string]any{}
		if s.Voice != "" {
			r.Options["voice"] = s.Voice
		}
		if s.MP3 {
			r.Options["preferred_format"] = "mp3"
		}
	}
	return r
}

// TTSURL asks where the spoken message is: POST /api/tts_get_url. The
// answer is the path of the clip on this Home Assistant ("/api/tts_proxy/
// <file>.mp3"), for Audio; a URL in the answer counts only by its path.
func (m *Manager) TTSURL(ctx context.Context, s Speech) (string, error) {
	var r struct {
		URL  string `json:"url"`
		Path string `json:"path"`
	}
	if err := m.post(ctx, "/api/tts_get_url", s.request(), &r); err != nil {
		return "", err
	}
	p := strings.TrimSpace(r.Path)
	if !strings.HasPrefix(p, "/") {
		if u, err := url.Parse(strings.TrimSpace(r.URL)); err == nil && u.Path != "" {
			p = u.RequestURI() // on this Home Assistant, whatever host it named
		}
	}
	if !strings.HasPrefix(p, "/api/") {
		return "", fmt.Errorf("%w's answer to tts_get_url names no clip on it", ErrRefused)
	}
	return p, nil
}

// Audio reads a file from this Home Assistant (GET path with the token:
// tts_get_url's answer) for the caller to stream: the body, which the
// caller closes, and its declared length (-1 unknown). The body fails with
// ErrAnswerTooLarge once it goes past max bytes, instead of ending; every
// other read error wraps ErrRefused. The client has no timeout of its own:
// the caller's context bounds the whole read.
func (m *Manager) Audio(ctx context.Context, path string, max int64) (io.ReadCloser, int64, error) {
	hc, u, tok, err := m.clientFor(0)
	if err != nil {
		return nil, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String()+path, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := hc.Do(req)
	if err != nil {
		return nil, 0, transportError(err)
	}
	if resp.StatusCode == http.StatusUnauthorized {
		resp.Body.Close()
		return nil, 0, fmt.Errorf("%w rejected the token (401)", ErrRefused)
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		return nil, 0, statusError(resp, tok)
	}
	return &audioBody{ReadCloser: resp.Body, left: max, over: fmt.Errorf("%w %s", ErrAnswerTooLarge, sizeText(max))}, resp.ContentLength, nil
}

// audioBody is an answer's body with a ceiling (ErrAnswerTooLarge past
// max bytes) whose read errors wrap ErrRefused.
type audioBody struct {
	io.ReadCloser
	left int64
	over error
}

func (b *audioBody) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if b.left <= 0 {
		n, err := b.ReadCloser.Read(p[:1]) // one byte past the limit tells: over, or the end
		if n > 0 {
			return 0, b.failed(b.over)
		}
		return 0, b.failed(err)
	}
	if int64(len(p)) > b.left {
		p = p[:b.left]
	}
	n, err := b.ReadCloser.Read(p)
	b.left -= int64(n)
	return n, b.failed(err)
}

// failed keeps io.EOF and nil, and marks the rest as Home Assistant's.
func (b *audioBody) failed(err error) error {
	if err == nil || err == io.EOF {
		return err
	}
	if errors.Is(err, context.DeadlineExceeded) {
		err = errors.New("did not finish in time")
	}
	return fmt.Errorf("%w's answer: %w", ErrRefused, err)
}

// sizeText is a byte count for an error message.
func sizeText(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%d MB", n>>20)
	case n >= 1<<10:
		return fmt.Sprintf("%d KB", n>>10)
	}
	return fmt.Sprintf("%d bytes", n)
}

// statusError is a refusal with its status and, when Home Assistant sent
// one, its message (shortened, without the token).
func statusError(resp *http.Response, tok string) error {
	var r struct {
		Message string `json:"message"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 4<<10)).Decode(&r) == nil && r.Message != "" {
		return fmt.Errorf("%w answered %s: %s", ErrRefused, resp.Status, clean(r.Message, tok))
	}
	return fmt.Errorf("%w answered %s", ErrRefused, resp.Status)
}

// clean is a text from Home Assistant's answer for an error message: control
// characters out, whitespace folded, the token removed, at most 200 runes.
func clean(s, tok string) string {
	s = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)), " ")
	if tok != "" {
		s = strings.ReplaceAll(s, tok, "[token]")
	}
	if n := []rune(s); len(n) > 200 {
		s = string(n[:200]) + "…"
	}
	return s
}
