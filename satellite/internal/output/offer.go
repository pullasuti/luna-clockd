package output

import (
	"reflect"
	"strconv"
	"strings"

	"github.com/yobert/alsa"
)

// What an open device takes before anything is asked of it, for the log when
// it refuses a parameter (asked, and offered): the ranges and the formats
// its first refine left in the hw params yobert/alsa keeps (the library's
// Device.Open starts from everything and lets the kernel narrow it). Read by
// name as the ring is (negotiatedRing): a library that moves them gives "",
// never a wrong number.

// The library's parameter numbers (its param.go), less the first interval
// parameter, 8: where each range sits in hwParams.Intervals. The buffer
// size's is hwParamBufferSize (pcm.go).
const (
	hwParamChannels   = 10 - 8
	hwParamRate       = 11 - 8
	hwParamPeriodSize = 13 - 8
)

// hwMaskFormat is the format mask's place in hwParams.Masks (the second
// mask, after the access type): 64 bits over two words.
const hwMaskFormat = 1

// HWOffer is what the open device d takes, for the log: channels, rate,
// formats, period and buffer, each as a range or the one value the device
// has; "" when the library's hw params cannot be read.
func HWOffer(d *alsa.Device) string {
	lo, hi, ok := hwRanges(d)
	if !ok {
		return ""
	}
	return "channels " + rng(lo[hwParamChannels], hi[hwParamChannels]) +
		" rate " + rng(lo[hwParamRate], hi[hwParamRate]) +
		" formats " + hwFormats(d) +
		" period " + rng(lo[hwParamPeriodSize], hi[hwParamPeriodSize]) +
		" buffer " + rng(lo[hwParamBufferSize], hi[hwParamBufferSize])
}

// hwRanges reads the min and the max of every interval of the device's hw
// params; ok is false when they are not where the library keeps them.
func hwRanges(d *alsa.Device) (lo, hi []uint32, ok bool) {
	if d == nil {
		return nil, nil, false
	}
	iv := reflect.ValueOf(d).Elem().FieldByName("hwparams")
	if iv.IsValid() && iv.Kind() == reflect.Struct {
		iv = iv.FieldByName("Intervals")
	}
	if !iv.IsValid() || iv.Kind() != reflect.Array || iv.Len() <= hwParamBufferSize {
		return nil, nil, false
	}
	lo, hi = make([]uint32, iv.Len()), make([]uint32, iv.Len())
	for i := range lo {
		e := iv.Index(i)
		mn, mx := e.FieldByName("Min"), e.FieldByName("Max")
		if !mn.IsValid() || mn.Kind() != reflect.Uint32 || !mx.IsValid() || mx.Kind() != reflect.Uint32 {
			return nil, nil, false
		}
		lo[i], hi[i] = uint32(mn.Uint()), uint32(mx.Uint())
	}
	return lo, hi, true
}

// hwFormats lists the formats in the device's format mask, the library's
// names to its last one and the kernel's beyond it (the packed three-byte
// ones), "none" for a mask without a bit, "" when the mask cannot be read.
func hwFormats(d *alsa.Device) string {
	if d == nil {
		return ""
	}
	mv := reflect.ValueOf(d).Elem().FieldByName("hwparams")
	if mv.IsValid() && mv.Kind() == reflect.Struct {
		mv = mv.FieldByName("Masks")
	}
	if !mv.IsValid() || mv.Kind() != reflect.Array || mv.Len() <= hwMaskFormat {
		return ""
	}
	bits := mv.Index(hwMaskFormat).FieldByName("Bits")
	if !bits.IsValid() || bits.Kind() != reflect.Array || bits.Len() < 2 || bits.Type().Elem().Kind() != reflect.Uint32 {
		return ""
	}
	var s []string
	for w := 0; w < 2; w++ {
		mask := bits.Index(w).Uint()
		for b := 0; b < 32; b++ {
			if mask&(1<<uint(b)) != 0 {
				s = append(s, formatName(w*32+b))
			}
		}
	}
	if len(s) == 0 {
		return "none"
	}
	return strings.Join(s, " ")
}

// packedFormats are the kernel's PCM formats beyond the library's last
// (uapi/sound/asound.h, SNDRV_PCM_FORMAT_*): the packed three-byte ones a
// device of these boards may take, and the few odd ones in between.
var packedFormats = map[int]string{
	20: "MU_LAW", 21: "A_LAW", 22: "IMA_ADPCM", 23: "MPEG", 24: "GSM",
	32: "S24_3LE", 33: "S24_3BE", 34: "U24_3LE", 35: "U24_3BE",
	36: "S20_3LE", 37: "S20_3BE", 38: "U20_3LE", 39: "U20_3BE",
	40: "S18_3LE", 41: "S18_3BE", 42: "U18_3LE", 43: "U18_3BE",
}

// formatName is a PCM format's name by its number: the library's to its
// last, the kernel's after it, the number for any other.
func formatName(n int) string {
	if n <= int(alsa.FormatTypeLast) {
		return alsa.FormatType(n).String()
	}
	if s, ok := packedFormats[n]; ok {
		return s
	}
	return "format" + strconv.Itoa(n)
}

// rng is a range as the log shows it: the one value where min and max are
// the same, nothing where the device has none (an empty interval).
func rng(lo, hi uint32) string {
	switch {
	case lo > hi:
		return "none"
	case lo == hi:
		return strconv.FormatUint(uint64(lo), 10)
	}
	return strconv.FormatUint(uint64(lo), 10) + "-" + strconv.FormatUint(uint64(hi), 10)
}
