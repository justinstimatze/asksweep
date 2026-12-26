package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/term"
)

const (
	readEvery = time.Minute
	readLimit = 50 * time.Second
	// remoteLimit is how long a read waits to learn whether the remote answers.
	remoteLimit = 15 * time.Second
)

// snapshot reads the workspace for asks watch: the list --mine asks, and
// every open ask whole. tafereel exports the local clone without a word when
// the remote is down, so the remote is asked first, and a read without it is
// marked stale. Writes spooled while it was down are sent before reading.
func (w *ws) snapshot() (snapshot, error) {
	n := snapshot{open: map[string]entry{}, today: w.c.today.Format(time.DateOnly), at: time.Now()}
	ctx, cancel := context.WithTimeout(context.Background(), remoteLimit)
	defer cancel()
	if err := (&ws{c: w.c, ctx: ctx}).reachable(); err != nil {
		n.stale = cleanLine(err.Error())
	} else if w.spoolLen() > 0 {
		n.note = w.replay()
	}
	ctx, cancel = context.WithTimeout(context.Background(), readLimit)
	defer cancel()
	tasks, _, err := (&ws{c: w.c, ctx: ctx}).export()
	if ctx.Err() != nil {
		return n, fmt.Errorf("no answer from tafereel in %s", readLimit)
	}
	if err != nil {
		return n, err
	}
	w.byUrgency(tasks)
	var asker []entry
	for _, t := range tasks {
		if !t.open() || t.ID[0] != 'a' {
			continue
		}
		it := w.item(t)
		e := entry{id: it.ID, project: cleanLine(it.Project), due: cleanLine(it.Due), text: cleanLine(it.Text), snoozed: it.Snoozed,
			why: cleanLine(it.Why), undo: cleanLine(it.Undo), advice: cleanLine(it.Advice), def: cleanLine(it.Default),
			headline: cleanLine(it.Headline), hold: it.Hold, clarify: cleanLine(it.Clarify), asked: day(t.filedAt()), from: cleanLine(it.Project)}
		if it.Worktree != "" {
			e.from += "/" + cleanLine(it.Worktree)
		}
		if by, _, _ := strings.Cut(it.RaisedBy, "@"); by != "asks" {
			e.from += " by " + cleanLine(by) // another machine's writer
		}
		e.opts = offered(it.Options, e.text, e.def)
		for _, c := range it.Comments {
			e.notes = append(e.notes, day(c.At)[5:]+" "+cleanLine(c.Text))
		}
		n.open[e.id] = e
		switch {
		case !w.waiting(t):
		case e.snoozed != "":
			n.snoozed++
		case e.clarify != "":
			asker = append(asker, e)
		default:
			n.list = append(n.list, e)
		}
	}
	n.list = append(inTurn(n.list, n.today), asker...)
	n.spool = w.spoolLen()
	return n, nil
}

// watch is asks watch: the live view on a terminal, or the list once when
// stdin or stdout is not one.
func (w *ws) watch() (string, error) {
	if !term.IsTerminal(int(os.Stdout.Fd())) || !term.IsTerminal(int(os.Stdin.Fd())) {
		n, err := w.snapshot()
		if err != nil {
			return "", err
		}
		return n.String(), nil
	}
	// git must fail, not ask for a password over the drawn screen.
	_ = os.Setenv("GIT_TERMINAL_PROMPT", "0")
	apart = true
	last := ""
	err := onTerminal(os.Stdin, os.Stdout, func() (err error) {
		last, err = w.watchLoop(os.Stdin, os.Stdout)
		return err
	})
	return last, err
}

// String is the whole list as plain lines, uncut.
func (n snapshot) String() string {
	s := newScreen(1<<16, 24)
	s.update(n)
	var b strings.Builder
	b.WriteString(s.header().text + "\n")
	if len(n.list) == 0 {
		b.WriteString("Nothing is waiting on you.\n")
	}
	for _, e := range n.list {
		due, _ := when(e, n.today)
		fmt.Fprintf(&b, "%s %s %s %s\n", due, e.id, e.project, e.title())
	}
	if n.note != "" {
		b.WriteString(cleanLine(n.note) + "\n")
	}
	if n.stale != "" {
		b.WriteString("not updated: " + n.stale + "\n")
	}
	return b.String()
}

const (
	enterScreen = "\x1b[?1049h\x1b[?25l\x1b[?7l\x1b[?2004h" // second screen, no cursor, no line wrap, marked pastes
	leaveScreen = "\x1b[0m\x1b[?2004l\x1b[?7h\x1b[?25h\x1b[?1049l"
)

// onTerminal runs f with the terminal in raw mode on its second screen, and
// puts it back however f ends, a panic included.
func onTerminal(in, out *os.File, f func() error) error {
	old, err := term.MakeRaw(int(in.Fd()))
	if err != nil {
		return err
	}
	defer func() {
		_, _ = out.WriteString(leaveScreen)
		_ = term.Restore(int(in.Fd()), old)
	}()
	_, _ = out.WriteString(enterScreen)
	return f()
}

// watchLoop runs until a quit key, a signal or the end of the input. It
// returns the outcome of a write that was still running then, for printing
// once the terminal is back.
func (w *ws) watchLoop(in, out *os.File) (string, error) {
	// A panic on another goroutine would end the program with the terminal
	// still raw, so each one hands its panic to this one.
	panics := make(chan string, 1)
	spawn := func(f func()) {
		go func() {
			defer func() {
				if p := recover(); p != nil {
					panics <- fmt.Sprintf("%v\n%s", p, debug.Stack())
				}
			}()
			f()
		}()
	}
	type read struct {
		gen  int
		snap snapshot
		err  error
	}
	type write struct {
		a   action
		out string
		err error
	}
	reads, writes := make(chan read, 1), make(chan write, 1)
	input := make(chan []byte)
	signals := make(chan os.Signal, 4)
	signal.Notify(signals, syscall.SIGWINCH, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT)
	defer signal.Stop(signals)
	spawn(func() {
		defer close(input)
		buf := make([]byte, 4096)
		for {
			n, err := in.Read(buf)
			if n > 0 {
				input <- bytes.Clone(buf[:n])
			}
			if err != nil {
				return
			}
		}
	})
	// here is the workspace as of now: the program can run for days, and
	// what is overdue follows the date.
	here := func() *ws { c := w.c; c.today = today(); return &ws{c: c} }
	// A read that began before a write ended may not show it, so a write
	// starts a new read and the older one's result is dropped.
	gen, inFlight := 0, false
	refresh := func() {
		gen++
		inFlight = true
		g := gen
		spawn(func() {
			n, err := here().snapshot()
			reads <- read{g, n, err}
		})
	}
	size := func() (int, int) {
		if wd, h, err := term.GetSize(int(out.Fd())); err == nil && wd > 0 && h > 0 {
			return wd, h
		}
		return 80, 24
	}
	s := newScreen(size())
	refresh()
	tick := time.NewTicker(readEvery)
	defer tick.Stop()
	var dec decoder
	// Leaving waits for a write in progress: an answer is two writes, and
	// stopping between them would record it and not close the ask. Asked a
	// second time, it does not wait.
	quitting := false
	var last, failed []string // what was saved on the way out, and what was not
	leave := func() bool {
		if s.saving == "" && len(s.unsent) == 0 || quitting {
			return true
		}
		quitting = true
		s.say("saving your answers, then quitting", false)
		return false
	}
	// left is what watchLoop returns: outcomes, and what was not saved.
	left := func() (string, error) {
		lost := failed
		if s.saving != "" {
			lost = append(lost, s.saving)
		}
		for _, u := range s.unsent {
			lost = append(lost, u.id)
		}
		if len(lost) > 0 {
			return strings.Join(last, ""), fmt.Errorf("NOT saved: %s", strings.Join(lost, ", "))
		}
		return strings.Join(last, ""), nil
	}
	start := func(a action) {
		spawn(func() {
			out, err := dispatch(here().c, a.do, []string{"--", a.id, a.text}, true)
			writes <- write{a, out, err}
		})
	}
	var escape <-chan time.Time
	for {
		s.now = time.Now()
		if quitting {
			for i := range s.unsent {
				s.unsent[i].at = s.now
			}
			if s.saving == "" && len(s.unsent) == 0 {
				return left()
			}
		}
		if a := s.next(); a.do != "" {
			start(a)
		}
		draw(out, s)
		var due <-chan time.Time
		if s.saving == "" && len(s.unsent) > 0 {
			at := s.unsent[0].at
			for _, u := range s.unsent {
				if u.at.Before(at) {
					at = u.at
				}
			}
			due = time.After(time.Until(at))
		}
		var keys []key
		select {
		case <-due:
		case p := <-panics:
			panic(p)
		case b, ok := <-input:
			if !ok { // the terminal is gone
				input = nil
				if !quitting && leave() {
					return left()
				}
				break
			}
			keys = dec.feed(b)
			escape = nil
			if len(dec.rest) > 0 {
				escape = time.After(50 * time.Millisecond)
			}
		case <-escape:
			keys, escape = dec.flush(), nil
		case sig := <-signals:
			if sig == syscall.SIGWINCH {
				s.w, s.h = size()
			} else if sig == syscall.SIGHUP && quitting {
				// A closing terminal can send this twice, and what is
				// unsaved still has to be saved.
			} else if leave() {
				return left()
			}
		case <-tick.C:
			if inFlight {
				s.readErr = "a read is taking over a minute"
			} else {
				refresh()
			}
		case r := <-reads:
			if r.gen != gen {
				if r.snap.note != "" {
					s.say(r.snap.note, true)
				}
				break
			}
			inFlight = false
			if r.err != nil {
				s.readErr = cleanLine(r.err.Error())
				if r.snap.note != "" {
					s.say(r.snap.note, true)
				}
				break
			}
			s.update(r.snap)
		case r := <-writes:
			s.saved(r.a, r.out, r.err)
			if quitting {
				if r.err != nil {
					failed = append(failed, r.a.id+" ("+clean(r.err.Error())+")")
				}
				last = append(last, clean(r.out))
				break
			}
			refresh()
		}
		s.now = time.Now()
		for _, k := range keys {
			was, on := s.mode, s.target.id
			a := s.key(k)
			switch a.do {
			case "":
			case "quit":
				if leave() {
					return left()
				}
			case "refresh":
				refresh()
			default:
				start(a)
			}
			// A key that chooses must come after the question is drawn, not
			// from keys that arrived together with the one that opened it.
			if s.mode == inReview && (was != inReview || s.target.id != on) {
				break
			}
		}
	}
}

// draw writes every line of the terminal in one write. No line ends in a
// newline, so nothing scrolls.
func draw(out io.Writer, s *screen) {
	ls := s.render()
	var b strings.Builder
	for i := range s.h {
		fmt.Fprintf(&b, "\x1b[%d;1H\x1b[2K", i+1)
		if i < len(ls) {
			fmt.Fprintf(&b, "\x1b[%sm%s\x1b[0m", ls[i].style, ls[i].text)
		}
	}
	_, _ = io.WriteString(out, b.String())
}

// decoder turns terminal input into keys. rest holds an unfinished sequence
// until the next bytes, or until flush reads it as it stands.
type decoder struct {
	rest  []byte
	paste bool
}

var escKeys = map[string]string{"[A": "up", "OA": "up", "[B": "down", "OB": "down", "[5~": "pgup", "[6~": "pgdn",
	"[C": "right", "OC": "right", "[D": "left", "OD": "left", "[H": "home", "OH": "home", "[1~": "home", "[F": "end", "OF": "end", "[4~": "end", "[Z": "shift-tab"}

func (d *decoder) feed(b []byte) []key {
	b = append(d.rest, b...)
	d.rest = nil
	var out []key
	for len(b) > 0 {
		if b[0] == 0x1b {
			seq, whole := escSeq(b)
			if !whole {
				d.rest = bytes.Clone(b)
				return out
			}
			b = b[1+len(seq):]
			switch {
			case seq == "[200~":
				d.paste = true
			case seq == "[201~":
				d.paste = false
			case escKeys[seq] != "" && !d.paste:
				out = append(out, key{name: escKeys[seq]})
			}
			continue
		}
		if !utf8.FullRune(b) {
			d.rest = bytes.Clone(b)
			return out
		}
		r, n := utf8.DecodeRune(b)
		b = b[n:]
		if d.paste && (r == '\r' || r == '\n' || r == '\t') {
			r = ' '
		}
		name := ""
		switch r {
		case '\r', '\n':
			name = "enter"
		case 0x7f, 0x08:
			name = "backspace"
		case '\t':
			name = "tab"
		case 0x02:
			name = "ctrl-b"
		case 0x03:
			name = "ctrl-c"
		case 0x04:
			name = "ctrl-d"
		case 0x06:
			name = "ctrl-f"
		case 0x15:
			name = "ctrl-u"
		case 0x17:
			name = "ctrl-w"
		default:
			if unicode.IsPrint(r) && r != utf8.RuneError {
				out = append(out, key{name: "rune", r: r, pasted: d.paste})
			}
			continue
		}
		if !d.paste {
			out = append(out, key{name: name})
		}
	}
	return out
}

// flush reads what is left once nothing more came: a lone ESC is the Esc key.
func (d *decoder) flush() []key {
	rest := d.rest
	d.rest = nil
	if len(rest) == 1 && rest[0] == 0x1b {
		return []key{{name: "esc"}}
	}
	return nil
}

// escSeq is the escape sequence b starts with, without its ESC, and whether
// all of it is there.
func escSeq(b []byte) (string, bool) {
	if len(b) < 2 {
		return "", false
	}
	switch b[1] {
	case '[':
		for i := 2; i < len(b); i++ {
			if b[i] >= 0x40 && b[i] <= 0x7e {
				return string(b[1 : i+1]), true
			}
		}
		return "", false
	case 'O':
		if len(b) < 3 {
			return "", false
		}
		return string(b[1:3]), true
	}
	return string(b[1:2]), true
}
