package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"unicode/utf8"

	"lenovo-satellite/internal/haapi"
)

// SoundsBackend: uploaded alarm sounds (cmd/clockd alarmsound.go) and the
// speech cache (alarmtts.go), optional.
type SoundsBackend interface {
	// Sounds is GET /api/sounds: {"sounds": [{"id", "sound", "name",
	// "bytes", "seconds", "format", "created", "used_by", "used_by_profiles",
	// "kind": "file" | "tts", and for "tts": "text", "engine", "voice",
	// "language", "role": "music" | "message"}], "bytes": {"used", "max"}}.
	Sounds() map[string]any
	// SoundUpload stores a file (name: the browser's file name, role:
	// "music" or "message", "" = music; body: the bytes) and answers its
	// entry. A refusal is a *StatusError (415, 409, 413); a body over the
	// limit comes back as *http.MaxBytesError; a bad role is a plain error
	// (400).
	SoundUpload(name, role string, body io.Reader) (map[string]any, error)
	// SoundDelete removes one: *StatusError 409 while an alarm uses it.
	SoundDelete(id string) error
	// SoundRole sets a sound's role ("music" or "message"; a plain error
	// for anything else, 400) and answers the list, like Sounds, also
	// while alarms or profiles use the sound. *StatusError 404 without
	// such a sound.
	SoundRole(id, role string) (map[string]any, error)
	// SoundTTS renders a text with Home Assistant once, stores the clip as
	// an uploaded sound and answers its entry (the same one for the same
	// text, engine, voice and language, without asking). Refusals:
	// haapi.ErrNotConfigured (503), a *StatusError (409 busy, 413 budget,
	// 415 a format the clock can't store, 502 Home Assistant's side with
	// its text), anything else a bad request (400).
	SoundTTS(ctx context.Context, req TTSRequest) (map[string]any, error)
	// TTSEngines lists the TTS entities of Home Assistant for the picker:
	// haapi.ErrNotConfigured (503), else its error (502).
	TTSEngines(ctx context.Context) ([]TTSEngine, error)
}

// TTSRequest is POST /api/sounds/tts's body: the text, the TTS entity and
// an optional voice and language.
type TTSRequest struct {
	Text     string `json:"text"`
	Engine   string `json:"engine"`
	Voice    string `json:"voice"`
	Language string `json:"language"`
}

// TTSEngine is one TTS entity of Home Assistant.
type TTSEngine struct {
	EntityID string `json:"entity_id"`
	Name     string `json:"name"`
}

// SoundRoleRequest is POST /api/sounds/{id}/role's body: the sound's new
// role, "music" or "message".
type SoundRoleRequest struct {
	Role string `json:"role"`
}

// maxSoundBody bounds an upload's body: a five-minute WAV in 48 kHz stereo
// is 55 MB (it becomes a few MB of FLAC); an MP3 is cut at five minutes.
const maxSoundBody = 60 << 20

// maxTTSBody bounds a render's JSON (the text is at most 300 runes).
const maxTTSBody = 8 << 10

// maxRoleBody bounds a role change's JSON ({"role": "message"}).
const maxRoleBody = 1 << 10

// StatusError is an error with the HTTP status the API answers with; a
// route that takes one answers its usual status for any other error.
type StatusError struct {
	Code int
	Err  error
}

func (e *StatusError) Error() string { return e.Err.Error() }
func (e *StatusError) Unwrap() error { return e.Err }

func (s *Server) soundRoutes(mux *http.ServeMux) {
	sb := func(w http.ResponseWriter) SoundsBackend {
		b, ok := s.Backend.(SoundsBackend)
		if !ok {
			httpError(w, http.StatusNotFound, errors.New("no uploaded sounds on this clock"))
		}
		return b
	}
	mux.HandleFunc("GET /api/sounds", func(w http.ResponseWriter, r *http.Request) {
		if b := sb(w); b != nil {
			writeJSON(w, b.Sounds())
		}
	})
	// the file is the raw request body (no multipart: it streams straight
	// through the cutter or the decoder and is never held whole);
	// ?name= is the browser's file name, ?role= music or message (absent:
	// music); anything else is the backend's refusal (400)
	mux.HandleFunc("POST /api/sounds", func(w http.ResponseWriter, r *http.Request) {
		b := sb(w)
		if b == nil {
			return
		}
		tooBig := errors.New("the file is over 60 MB")
		if r.ContentLength > maxSoundBody {
			httpError(w, http.StatusRequestEntityTooLarge, tooBig)
			return
		}
		q := r.URL.Query()
		name, role := q.Get("name"), q.Get("role")
		s.Log.Info("web: alarm sound upload", "name", name, "role", role, "bytes", r.ContentLength, "peer", r.RemoteAddr)
		m, err := b.SoundUpload(name, role, http.MaxBytesReader(w, r.Body, maxSoundBody))
		if err != nil {
			var over *http.MaxBytesError
			if errors.As(err, &over) {
				httpError(w, http.StatusRequestEntityTooLarge, tooBig)
				return
			}
			httpStatusError(w, http.StatusBadRequest, err)
			return
		}
		s.Log.Info("web: alarm sound stored", "name", m["name"], "id", m["id"])
		writeJSON(w, m)
	})
	mux.HandleFunc("DELETE /api/sounds/{id}", func(w http.ResponseWriter, r *http.Request) {
		b := sb(w)
		if b == nil {
			return
		}
		if err := b.SoundDelete(r.PathValue("id")); err != nil {
			httpStatusError(w, http.StatusNotFound, err)
			return
		}
		s.Log.Info("web: alarm sound deleted", "id", r.PathValue("id"), "peer", r.RemoteAddr)
		writeJSON(w, b.Sounds())
	})
	// a sound's role (music or message), {"role": "..."}: the list back,
	// like a delete. A bad role is the backend's refusal (400), an unknown
	// id 404.
	mux.HandleFunc("POST /api/sounds/{id}/role", func(w http.ResponseWriter, r *http.Request) {
		b := sb(w)
		if b == nil {
			return
		}
		var req SoundRoleRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRoleBody)).Decode(&req); err != nil {
			httpError(w, http.StatusBadRequest, err)
			return
		}
		id := r.PathValue("id")
		m, err := b.SoundRole(id, req.Role)
		if err != nil {
			httpStatusError(w, http.StatusBadRequest, err)
			return
		}
		s.Log.Info("web: alarm sound role", "id", id, "role", req.Role, "peer", r.RemoteAddr)
		writeJSON(w, m)
	})
	// a text rendered by Home Assistant once and kept as a sound; the
	// answer is its entry, like an upload's. The text stays out of the log.
	mux.HandleFunc("POST /api/sounds/tts", func(w http.ResponseWriter, r *http.Request) {
		b := sb(w)
		if b == nil {
			return
		}
		var req TTSRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxTTSBody)).Decode(&req); err != nil {
			httpError(w, http.StatusBadRequest, err)
			return
		}
		s.Log.Info("web: alarm speech render", "engine", req.Engine, "voice", req.Voice, "language", req.Language,
			"chars", utf8.RuneCountInString(req.Text), "peer", r.RemoteAddr)
		m, err := b.SoundTTS(r.Context(), req)
		if err != nil {
			if errors.Is(err, haapi.ErrNotConfigured) {
				httpError(w, http.StatusServiceUnavailable, haapi.ErrNotConfigured)
				return
			}
			httpStatusError(w, http.StatusBadRequest, err)
			return
		}
		s.Log.Info("web: alarm speech stored", "id", m["id"], "engine", m["engine"])
		writeJSON(w, m)
	})
	// the TTS entities for the picker (the entity list is cached 30 s)
	mux.HandleFunc("GET /api/sounds/tts/engines", func(w http.ResponseWriter, r *http.Request) {
		b := sb(w)
		if b == nil {
			return
		}
		list, err := b.TTSEngines(r.Context())
		if err != nil {
			haUnavailable(w, err)
			return
		}
		writeJSON(w, map[string]any{"engines": list})
	})
}

// haUnavailable answers an error from a Home Assistant call: 503 with the
// fixed text when the API is not set up, else 502 with the error's.
func haUnavailable(w http.ResponseWriter, err error) {
	if errors.Is(err, haapi.ErrNotConfigured) {
		httpError(w, http.StatusServiceUnavailable, haapi.ErrNotConfigured)
		return
	}
	httpError(w, http.StatusBadGateway, err)
}

// httpStatusError answers err as a *StatusError with its code, else with code.
func httpStatusError(w http.ResponseWriter, code int, err error) {
	var se *StatusError
	if errors.As(err, &se) {
		httpError(w, se.Code, se.Err)
		return
	}
	httpError(w, code, err)
}
