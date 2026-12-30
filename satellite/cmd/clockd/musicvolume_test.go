package main

import (
	"io"
	"log/slog"
	"path/filepath"
	"testing"

	"lenovo-satellite/internal/config"
)

// Music Assistant's volume is in state.json after a restart's flush, 0 too,
// and beside the speaker's own.
func TestMusicVolumeSaved(t *testing.T) {
	d := &daemon{log: slog.New(slog.NewTextHandler(io.Discard, nil)), statePath: filepath.Join(t.TempDir(), "state.json")}
	d.saveVolume(0.4)
	d.sw = newSwitchSavers(d)
	for _, v := range []int{78, 0} {
		d.sw.musicVol.Set(v)
		d.sw.flush()
		st := config.LoadState(d.statePath)
		if st.MusicVolume == nil || *st.MusicVolume != v || st.Volume == nil || *st.Volume != 0.4 {
			t.Errorf("after %d: %+v", v, st)
		}
	}
}
