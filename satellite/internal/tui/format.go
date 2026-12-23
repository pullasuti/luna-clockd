package tui

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// Text for durations and ages, as the web UI words them.

// dur formats seconds as the web UI does: "3d 4h 5m", "2h 9m", "12m", "0m".
func dur(sec float64) string {
	s := int64(sec)
	if s < 0 {
		s = 0
	}
	d, h, m := s/86400, s%86400/3600, s%3600/60
	var b strings.Builder
	if d > 0 {
		fmt.Fprintf(&b, "%dd ", d)
	}
	if h > 0 {
		fmt.Fprintf(&b, "%dh ", h)
	}
	fmt.Fprintf(&b, "%dm", m)
	return b.String()
}

// ago: "just now" (under 90 s) or "10m ago".
func ago(sec float64) string {
	if sec < 90 {
		return "just now"
	}
	return dur(sec) + " ago"
}

// clock parses the clock's local_time ("2006-01-02 15:04:05 MST"). With the
// clock's UTC offset (off, from clockd 1.8.16) the result is the right
// instant on any PC; without it a zone name this PC's zone doesn't know
// parses as UTC (Go invents a zero offset), so only the wall time holds and
// countdowns are off by the clock's offset.
func clock(localTime string, off *int) (time.Time, bool) {
	if off != nil && len(localTime) > 20 {
		t, err := time.ParseInLocation(time.DateTime, localTime[:19], time.FixedZone(localTime[20:], *off))
		return t, err == nil
	}
	t, err := time.Parse("2006-01-02 15:04:05 MST", localTime)
	if err != nil {
		// without the zone name (a clock in UTC says "UTC"; others "+0200")
		t, err = time.Parse("2006-01-02 15:04:05 -0700", localTime)
	}
	return t, err == nil
}

// weatherLabel names a Home Assistant condition in words.
var weatherLabel = map[string]string{
	"sunny": "Sunny", "clear-night": "Clear", "partlycloudy": "Partly cloudy",
	"cloudy": "Cloudy", "fog": "Fog", "rainy": "Rain", "pouring": "Heavy rain",
	"lightning": "Thunder", "lightning-rainy": "Thunderstorm", "snowy": "Snow",
	"snowy-rainy": "Sleet", "hail": "Hail", "windy": "Windy", "windy-variant": "Windy",
	"exceptional": "Exceptional",
}

var dayNames = []string{"Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"}

// dayList names repeat days shortly: "Mon to Fri", "Sat and Sun", "Mon, Wed, Fri".
func dayList(days []int) string {
	var on [7]bool
	n := 0
	for _, d := range days {
		if d >= 0 && d <= 6 && !on[d] {
			on[d] = true
			n++
		}
	}
	switch n {
	case 0:
		return "once"
	case 7:
		return "every day"
	}
	if on[1] && on[2] && on[3] && on[4] && on[5] && n == 5 {
		return "Mon to Fri"
	}
	if on[0] && on[6] && n == 2 {
		return "Sat and Sun"
	}
	var names []string
	for d, yes := range on {
		if yes {
			names = append(names, dayNames[d])
		}
	}
	return strings.Join(names, ", ")
}

// hhmm is a clock time without seconds.
func hhmm(t time.Time) string { return t.Format("15:04") }

// pct rounds a 0..1 value to whole percent.
func pct(v float64) int { return int(math.Round(v * 100)) }

// wrap breaks text into lines of at most width columns at spaces (a word
// longer than width is cut).
func wrap(text string, width int) []string {
	if width < 4 {
		return []string{Cut(text, width)}
	}
	var lines []string
	cur := ""
	for _, w := range strings.Fields(text) {
		if cur == "" {
			cur = w
		} else if runeLen(cur)+1+runeLen(w) <= width {
			cur += " " + w
		} else {
			lines = append(lines, cur)
			cur = w
		}
	}
	if cur != "" || len(lines) == 0 {
		lines = append(lines, cur)
	}
	for i, l := range lines {
		lines[i] = Cut(l, width)
	}
	return lines
}

// sizeText words a size in bytes as the web page's fmtSize does.
func sizeText(b float64) string {
	switch {
	case b >= 1e9:
		return strconv.FormatFloat(b/1e9, 'f', 1, 64) + " GB"
	case b >= 1e6:
		return strconv.FormatFloat(b/1e6, 'f', 1, 64) + " MB"
	case b >= 1e3:
		return strconv.Itoa(int(b/1e3+0.5)) + " kB"
	}
	return strconv.Itoa(int(b)) + " B"
}
