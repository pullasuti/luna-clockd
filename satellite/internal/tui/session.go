package tui

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// SessionStore keeps the session token per clock between runs. The token is
// a login: as valuable as a password, so the file is 0600 in a 0700
// directory, and nothing ever prints it.
type SessionStore interface {
	Load(host string) (token string, err error)
	Save(host, token string) error
	Clear(host string) error
}

// FileStore: ~/.config/clocktui/<host>.session (XDG_CONFIG_HOME honoured).
type FileStore struct{ dir string }

// ConfigDir is the clocktui config directory, created 0700.
func ConfigDir() (string, error) {
	base := os.Getenv("XDG_CONFIG_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(home, ".config")
	}
	dir := filepath.Join(base, "clocktui")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return dir, nil
}

func NewFileStore() (*FileStore, error) {
	dir, err := ConfigDir()
	if err != nil {
		return nil, err
	}
	return &FileStore{dir: dir}, nil
}

// path is the session file of a clock; host is "host" or "host:port" from
// the URL, so it has no separator, but anything strange is replaced.
func (f *FileStore) path(host string) string {
	host = strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == ':' || r == '-' || r == '[' || r == ']' {
			return r
		}
		return '_'
	}, host)
	return filepath.Join(f.dir, host+".session")
}

// ErrNoSession: no token stored for this clock.
var ErrNoSession = errors.New("no session")

func (f *FileStore) Load(host string) (string, error) {
	b, err := os.ReadFile(f.path(host))
	if err != nil {
		if os.IsNotExist(err) {
			return "", ErrNoSession
		}
		return "", err
	}
	tok := strings.TrimSpace(string(b))
	if tok == "" {
		return "", ErrNoSession
	}
	return tok, nil
}

func (f *FileStore) Save(host, token string) error {
	return os.WriteFile(f.path(host), []byte(token+"\n"), 0o600)
}

func (f *FileStore) Clear(host string) error {
	err := os.Remove(f.path(host))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// MemoryStore keeps sessions in process (tests; on the clock there is no
// config directory to keep).
type MemoryStore map[string]string

func (m MemoryStore) Load(host string) (string, error) {
	t, ok := m[host]
	if !ok {
		return "", ErrNoSession
	}
	return t, nil
}
func (m MemoryStore) Save(host, token string) error { m[host] = token; return nil }
func (m MemoryStore) Clear(host string) error       { delete(m, host); return nil }
