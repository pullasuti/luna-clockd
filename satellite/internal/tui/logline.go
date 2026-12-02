package tui

import (
	"regexp"
	"strings"
	"time"
)

// The log view as the web page shows it: the time, a level tag in its
// colour, the message, then the details (key=value) dim; a dated rule where
// the day changes. r switches to the raw lines.

type logLine struct {
	date, clock, level, msg, kv string
}

var (
	logKV    = regexp.MustCompile(`(\w[\w.]*)=("(?:[^"\\]|\\.)*"|\S*)`)
	logLib   = regexp.MustCompile(`^(\d{4})/(\d\d)/(\d\d) (\d\d:\d\d:\d\d) (.*)$`)      // Go's log package
	logStart = regexp.MustCompile(`^\w{3} \w{3} +\d+ (\d\d:\d\d:\d\d) \w+ \d{4} (.*)$`) // start.sh's date
)

// parseLog splits one line of /tmp/clockd.log.
func parseLog(l string) logLine {
	if strings.HasPrefix(l, "time=") {
		var out logLine
		var kv []string
		for _, m := range logKV.FindAllStringSubmatch(l, -1) {
			v := m[2]
			if strings.HasPrefix(v, `"`) && len(v) >= 2 {
				v = strings.NewReplacer(`\"`, `"`, `\\`, `\`).Replace(v[1 : len(v)-1])
			}
			switch m[1] {
			case "time":
				if len(v) >= 19 {
					out.date, out.clock = v[:10], v[11:19]
				}
			case "level":
				out.level = v
			case "msg":
				out.msg = v
			default:
				kv = append(kv, m[1]+"="+v)
			}
		}
		if out.level == "" {
			out.level = "INFO"
		}
		out.kv = strings.Join(kv, "  ")
		return out
	}
	if m := logLib.FindStringSubmatch(l); m != nil {
		return logLine{date: m[1] + "-" + m[2] + "-" + m[3], clock: m[4], msg: m[5]}
	}
	if m := logStart.FindStringSubmatch(l); m != nil {
		return logLine{clock: m[1], msg: m[2]}
	}
	return logLine{msg: l}
}

// logRows turns lines into the rows drawn: a date rule where the day
// changes, then the line.
func logRows(lines []string) []logLine {
	var out []logLine
	day := ""
	for _, l := range lines {
		ll := parseLog(l)
		if ll.date != "" && ll.date != day {
			day = ll.date
			label := day
			if t, err := time.Parse("2006-01-02", day); err == nil {
				label = t.Format("Mon 2 Jan 2006")
			}
			out = append(out, logLine{date: "rule", msg: label})
		}
		out = append(out, ll)
	}
	return out
}

// drawLogLine paints one formatted row.
func (m *Model) drawLogLine(s *Screen, y int, ll logLine, p palette) {
	W := s.W
	if ll.date == "rule" {
		line, lead := '─', "── "
		if !m.U() {
			line, lead = '-', "-- "
		}
		x := s.Write(0, y, lead+ll.msg+" ", p.dim)
		s.Fill(x, y, W-x, line, p.dim)
		return
	}
	x := 0
	if ll.clock != "" {
		x = s.Write(0, y, ll.clock+" ", p.dim)
	}
	if ll.level != "" {
		a := p.dim
		switch ll.level {
		case "ERROR":
			a = p.err
		case "WARN":
			a = C(CWarn) | Bold
		case "INFO":
			a = C(COk)
		}
		x = s.Write(x, y, Pad(ll.level, 5)+" ", a)
	}
	ma := Attr(0)
	if ll.level == "ERROR" {
		ma = p.err
	}
	x = s.Write(x, y, Cut(ll.msg, max(0, W-x)), ma)
	if ll.kv != "" && W-x > 4 {
		s.Write(x+2, y, Cut(ll.kv, W-x-2), p.dim)
	}
}
