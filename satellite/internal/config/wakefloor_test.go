package config

import (
	"os"
	"path/filepath"
	"testing"
)

func loadVoice(t *testing.T, file string) Voice {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(p, []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	return s.Get().Voice
}

// A config file from before the level floor has the floor off.
func TestOldConfigHasNoWakeLevelFloor(t *testing.T) {
	if v := loadVoice(t, `{"voice":{"wake_sensitivity":"moderate"}}`); v.WakeMinLevelDB != 0 {
		t.Errorf("floor %v dB in an old config, want 0 (off)", v.WakeMinLevelDB)
	}
}

// The floor is set with the key voice.wake_min_level_db.
func TestConfigKeepsTheWakeLevelFloor(t *testing.T) {
	if v := loadVoice(t, `{"voice":{"wake_min_level_db":-37}}`); v.WakeMinLevelDB != -37 {
		t.Errorf("floor %v dB, want -37", v.WakeMinLevelDB)
	}
}
