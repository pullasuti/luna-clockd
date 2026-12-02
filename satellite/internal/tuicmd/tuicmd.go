// Package tuicmd is the clocktui program: flags, the terminal, the app.
// cmd/clocktui runs it on a PC; `clockd -tui` runs it on the clock itself,
// over clockd's local socket (logged in by being root: no button press).
package tuicmd

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/term"

	"lenovo-satellite/internal/termcaps"
	"lenovo-satellite/internal/tui"
)

// Main runs the TUI with args (without the program name) and returns the
// exit code. defAddr is the default clock (clocktui: an adb forward on the
// PC; clockd -tui: the clock's own local socket, logged in as root).
func Main(name string, args []string, version, defAddr string) int {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	var (
		addr      = fs.String("addr", defAddr, "the clock's web UI: http://<clock>[:port] (from a PC: after `adb forward tcp:18080 tcp:80`), or unix:<socket> on the clock")
		render    = fs.String("render", "", "draw one frame to this file as plain text and exit (no terminal needed; - is stdout)")
		size      = fs.String("size", "80x24", "the frame size for -render")
		login     = fs.Bool("login", false, "forget the stored session and log in again")
		noSession = fs.Bool("no-session", false, "do not keep the session between runs")
		noColor   = fs.Bool("no-color", false, "no colour (bold, dim and reverse stay)")
		plain     = fs.Bool("plain", false, "no attributes at all (like TERM=dumb)")
		ascii     = fs.Bool("ascii", false, "ASCII frames and bars, no Unicode (the automatic fallback for TERM=dumb and non-UTF-8 locales)")
		utf8      = fs.Bool("utf8", false, "Unicode frames even without a UTF-8 locale (when the terminal is UTF-8 but LANG is not)")
		theme     = fs.String("theme", "", "colours: dark (blue), purple, light (default: dark, or light on a light terminal)")
		caps      = fs.Bool("caps", false, "ask the terminal what it can do (colours, background, images, sync output), print it and exit")
		graphs    = fs.String("graphs", "braille", "Home's graphs: braille (twice the history) or blocks")
		faceMode  = fs.String("face", "text", "Home's clock card: text (the clock's display), picture (as an image, Kitty graphics terminals), time (drawn here); f switches")
		noMouse   = fs.Bool("no-mouse", false, "no mouse reporting (tabs, rows, wheel)")
		noMotion  = fs.Bool("no-motion", false, "no animation: blinks, spinner, eyes, intro")
		noIntro   = fs.Bool("no-intro", false, "no teaser at start")
		v         = fs.Bool("v", false, "print the version")
	)
	fs.Usage = func() {
		out := fs.Output()
		fmt.Fprintln(out, "clocktui: the clock's web UI in a terminal")
		fmt.Fprintln(out, "\nKeys: Tab clocks  ? help  r refresh  Ctrl-L redraw  q quit")
		fmt.Fprintln(out, "")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *v {
		fmt.Println("clocktui", version)
		return 0
	}
	if fs.NArg() > 1 {
		fmt.Fprintln(os.Stderr, "clocktui: one clock address, not", fs.Args())
		return 2
	}
	if fs.NArg() == 1 {
		*addr = fs.Arg(0)
	}
	ua := "clocktui/" + version

	local := strings.HasPrefix(*addr, "unix:") // clockd -tui on the clock: root, no login, no session file
	if local && os.Getenv("LANG") == "" && os.Getenv("LC_ALL") == "" && os.Getenv("LC_CTYPE") == "" {
		*utf8 = true // adb and ssh shells on the clock set no locale; the terminal at the other end is a PC's
	}
	var store tui.SessionStore = tui.MemoryStore{}
	if !*noSession && !local {
		f, err := tui.NewFileStore()
		if err != nil {
			fmt.Fprintf(os.Stderr, "clocktui: %v (or -no-session)\n", err)
			return 1
		}
		store = f
	}
	if *login {
		if u, err := url.Parse(*addr); err == nil {
			store.Clear(u.Host)
		}
	}

	if *caps {
		return printCaps()
	}
	if *render != "" {
		return renderFrame(*addr, *render, *size, store, ua)
	}

	t, err := tui.Open()
	if err != nil {
		fmt.Fprintln(os.Stderr, "clocktui:", err)
		return 2
	}
	style := tui.DetectStyle(os.Getenv)
	if os.Getenv("TERM") == "" && t.Caps.Answered() {
		style = tui.Style256 // no TERM came along (adb), but a terminal answered: a real one
	}
	if *plain || *ascii {
		style = tui.StylePlain
	} else if !*utf8 && !tui.UTF8Locale(os.Getenv) {
		style = tui.StylePlain // the frames would show as "â" lines
	} else if *noColor && style >= tui.Style256 {
		style = tui.StyleMono
	}
	if style == tui.StylePlain {
		*noMouse = true // a dumb terminal has no mouse to report
	}
	tui.Mouse = !*noMouse
	motion := !*noMotion
	m := tui.NewModel(style, motion, motion && !*noIntro, motion)
	c := t.Caps
	if *theme == "" { // follow the terminal: light on a light background
		*theme = "dark"
		if c.Background != nil && !c.Dark {
			*theme = "light"
		}
	}
	m.Pal = tui.Theme(*theme)
	if style == tui.Style256 && c.TrueColor {
		style = tui.StyleTrue
		m.Style = style
	}
	tui.SyncOutput = c.SyncOutput && style != tui.StylePlain
	m.Braille = *graphs != "blocks"
	// pictures: Kitty graphics, not through tmux or screen (they answer for
	// the terminal and pass no pictures on)
	term := os.Getenv("TERM")
	m.Pictures = c.Kitty && os.Getenv("TMUX") == "" && !strings.HasPrefix(term, "screen") && !strings.HasPrefix(term, "tmux") && style != tui.StylePlain
	m.CellW, m.CellH = c.CellW, c.CellH
	switch *faceMode {
	case "picture":
		if m.Pictures {
			m.FaceMode = tui.FacePicture
		}
	case "time":
		m.FaceMode = tui.FaceTime
	}
	app, err := tui.NewApp(t, os.Stdout, m, *addr, ua, store)
	if err != nil {
		t.Close()
		fmt.Fprintln(os.Stderr, "clocktui:", err)
		return 2
	}
	t.SetTitle("clocktui")
	err = app.Run(context.Background())
	t.Close()
	switch {
	case err == nil:
		return 0
	case errors.Is(err, tui.ErrInterrupted):
		return 130
	default:
		fmt.Fprintln(os.Stderr, "clocktui:", err)
		return 1
	}
}

// renderFrame reads the clock once and writes one frame as text: for a
// look without a terminal (adb shell, a script, a log).
func renderFrame(addr, file, size string, store tui.SessionStore, ua string) int {
	w, h := 80, 24
	if p := strings.SplitN(strings.ToLower(size), "x", 2); len(p) == 2 {
		a, err1 := strconv.Atoi(p[0])
		b, err2 := strconv.Atoi(p[1])
		if err1 != nil || err2 != nil || a < 8 || b < 4 || a > 400 || b > 200 {
			fmt.Fprintln(os.Stderr, "clocktui: -size is WIDTHxHEIGHT")
			return 2
		}
		w, h = a, b
	}
	c, err := tui.NewClient(addr, ua, store)
	if err != nil {
		fmt.Fprintln(os.Stderr, "clocktui:", err)
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := c.Me(ctx); err != nil {
		if tui.IsUnauthorized(err) {
			fmt.Fprintln(os.Stderr, "clocktui: login required: run clocktui in a terminal once to log in")
			return 3
		}
		fmt.Fprintln(os.Stderr, "clocktui:", err)
		return 1
	}
	m := tui.NewModel(tui.StylePlain, false, false, false)
	if s, err := c.Status(ctx); err == nil {
		m.SetStatus(s, time.Now())
	}
	if a, err := c.Alarms(ctx); err == nil {
		m.Alarms = a
	}
	if p, err := c.Clocks(ctx); err == nil {
		m.Clocks = p
	}
	if cfg, err := c.Config(ctx); err == nil {
		m.Cfg = cfg
	}
	if ssid, err := c.Wifi(ctx); err == nil {
		m.SSID = ssid
	}
	m.Now = time.Now()
	sc := tui.NewScreen(w, h)
	m.Draw(sc)
	if file == "-" {
		fmt.Print(sc.Text())
		return 0
	}
	if err := os.WriteFile(file, []byte(sc.Text()), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "clocktui:", err)
		return 1
	}
	return 0
}

// printCaps asks the terminal (raw mode for the answers, put back after)
// and prints what it said.
func printCaps() int {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		fmt.Fprintln(os.Stderr, "clocktui:", tui.ErrNotTerminal)
		return 2
	}
	st, err := term.MakeRaw(fd)
	if err != nil {
		fmt.Fprintln(os.Stderr, "clocktui:", err)
		return 1
	}
	c := termcaps.Probe(termcaps.NewSource(os.Stdin), os.Stdout, os.Getenv, 300*time.Millisecond)
	term.Restore(fd, st)
	fmt.Print(c.String())
	if !strings.HasSuffix(c.String(), "\n") {
		fmt.Println()
	}
	return 0
}
