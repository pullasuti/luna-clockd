package main

// tooQuiet reports whether a wake word score that reached its threshold came
// from sound too quiet for a spoken word. The wake word models score quiet
// room sound as high as a voice, because the processing in front of them
// brings both to the same level; the level before it tells them apart.
//
// minDB is voice.wake_min_level_db: the lowest level, in dBFS, that the
// loudest 50 ms of the last second must have before any processing (0 or
// higher: no floor).
func tooQuiet(minDB float64, sounding bool, lv *wakeLevels) bool {
	// While the clock plays sound the raw microphones hold its own speaker,
	// and without the raw signal (the vendor's source) there is nothing to
	// measure.
	if minDB >= 0 || sounding || lv == nil || lv.Raw == nil {
		return false
	}
	// the automatic headroom (<= 0) lowered the capture gain: add it back
	return lv.Raw.LoudDB-lv.HeadroomDB < minDB
}
