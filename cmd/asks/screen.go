package main

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// entry is one open ask as asks watch shows it. Its text is cleaned when it
// is read, so nothing filed by someone else reaches the terminal raw.
type entry struct {
	id, project, due, text, snoozed string
	body                            string // the whole item, as asks show prints it
}

// snapshot is one read of the workspace.
type snapshot struct {
	list    []entry          // what is waiting, most urgent first
	open    map[string]entry // every open ask by id, snoozed ones too
	snoozed int
	today   string
	at      time.Time
	note    string // something to tell the person, such as a failed ASKS_ON_ANSWER
	spool   int    // writes waiting for the remote
	stale   string // why this is only this machine's copy, "" when the remote was read
}

type mode int

const (
	inList    mode = iota
	inLine         // typing an id and an answer under the list
	inDetail       // reading one ask whole
	inAnswer       // typing an answer to target
	inConfirm      // target and the answer are shown; Enter saves
	inSnooze       // typing the date target is put off until
)

// screen is everything asks watch shows and the keys it is given. It does no
// input or output: key returns what to do, and render the lines to draw.
type screen struct {
	w, h int
	mode mode
	back mode // the list or the detail a prompt returns to

	snap    snapshot
	readErr string
	sel     int // index in snap.list; it follows the selected id across reads
	top     int

	// target is the ask the detail, a prompt or the confirmation is about.
	// It is copied when that view opens and never looked up again by
	// position, so a read that reorders the list cannot change it.
	target entry
	input  []rune
	answer string
	scroll int
	pages  int // how far the last render could scroll

	msg    string
	msgBad bool
	saving string            // the ask being written, "" when idle
	queued map[string]string // answers in the spool, by id
	drafts map[string]string // answers whose save failed, by id
}

func newScreen(w, h int) *screen {
	return &screen{w: w, h: h, queued: map[string]string{}, drafts: map[string]string{}}
}

// action is what a key asks the caller to do.
type action struct {
	do       string // "", quit, refresh, answer or snooze
	id, text string
}

// key is one keypress. name is "rune" for a printable character. pasted text
// is never a command.
type key struct {
	name   string
	r      rune
	pasted bool
}

// tooSmall is a pane that cannot show an id, an answer and the keys, where
// nothing may be answered.
func (s *screen) tooSmall() bool { return s.w < 20 || s.h < 4 }

func (s *screen) say(msg string, bad bool) {
	s.msg, s.msgBad = cleanLine(msg), bad
}

// update takes a new read. The selection stays on the same ask, or on the
// place it had when that ask is gone.
func (s *screen) update(n snapshot) {
	id := ""
	if s.sel < len(s.snap.list) {
		id = s.snap.list[s.sel].id
	}
	if n.stale != "" {
		n.at = s.snap.at // the last time the remote was read
	}
	s.snap, s.readErr = n, n.stale
	if i := slices.IndexFunc(n.list, func(e entry) bool { return e.id == id }); i >= 0 {
		s.sel = i
	}
	s.clamp()
	for id := range s.queued {
		if _, open := n.open[id]; !open || n.spool == 0 {
			delete(s.queued, id)
		}
	}
	if s.mode != inList && s.mode != inLine {
		if e, open := n.open[s.target.id]; !open {
			s.say(s.target.id+" was closed elsewhere", true)
		} else if s.mode == inDetail {
			s.target = e
		}
	}
	if n.note != "" {
		s.say(n.note, true)
	}
}

func (s *screen) clamp() { s.sel = max(0, min(s.sel, len(s.snap.list)-1)) }

// saved takes the outcome of a write. A settled ask leaves the list at once,
// before the next read; one whose answer went to the spool stays, marked.
func (s *screen) saved(a action, out string, err error) {
	s.saving = ""
	if err != nil {
		if a.do == "answer" {
			s.drafts[a.id] = a.text
			s.say(a.id+" NOT saved: "+err.Error()+" (a brings your words back)", true)
		} else {
			s.say(a.id+" not snoozed: "+err.Error(), true)
		}
		return
	}
	delete(s.drafts, a.id)
	s.say(strings.ReplaceAll(strings.TrimSpace(strings.TrimPrefix(out, "ok ")), "\n", " · "), strings.Contains(out, onAnswerFailed) || strings.Contains(out, "\nnot posted to "))
	if strings.Contains(out, "spooled: ") {
		if a.do == "answer" {
			s.queued[a.id] = cleanLine(a.text)
		}
		return
	}
	if i := slices.IndexFunc(s.snap.list, func(e entry) bool { return e.id == a.id }); i >= 0 {
		s.snap.list = slices.Delete(slices.Clone(s.snap.list), i, i+1)
		if i < s.sel {
			s.sel--
		}
		s.clamp()
	}
	if a.do == "answer" {
		delete(s.snap.open, a.id)
	}
	if s.mode == inDetail && s.target.id == a.id {
		s.mode = inList
	}
}

// lineRe is an id and an answer typed in one go: 2314 yes, A-2314 yes or
// A-2314: yes. The answer may be missing.
var lineRe = regexp.MustCompile(`^\s*(?:[aA]-?)?([0-9]+)(?:\s*:\s*|\s+|$)(.*)$`)

// dashRe is what is left of a-2314 yes once its a has opened the answer
// prompt.
var dashRe = regexp.MustCompile(`^-([0-9]+)(?:\s*:\s*|\s+)(.*\S)`)

func (s *screen) key(k key) action {
	if k.name == "ctrl-c" {
		return action{do: "quit"}
	}
	if s.tooSmall() {
		if k.name == "rune" && k.r == 'q' && !k.pasted && (s.mode == inList || s.mode == inDetail) {
			return action{do: "quit"}
		}
		return action{}
	}
	if s.mode == inList || s.mode == inDetail {
		if k.name == "esc" || !s.msgBad {
			s.msg, s.msgBad = "", false
		}
	}
	switch s.mode {
	case inList:
		return s.listKey(k)
	case inDetail:
		return s.detailKey(k)
	case inConfirm:
		switch k.name {
		case "enter":
			if s.saving != "" {
				s.say("still saving "+s.saving+"; press Enter again", false)
				return action{}
			}
			s.mode, s.saving, s.msg = s.back, s.target.id, ""
			return action{do: "answer", id: s.target.id, text: s.answer}
		case "esc":
			s.mode, s.input, s.scroll, s.msg = inAnswer, []rune(s.answer), 0, ""
		default:
			s.scrollKey(k)
		}
		return action{}
	}
	return s.promptKey(k)
}

func (s *screen) listKey(k key) action {
	n := len(s.snap.list)
	page := max(1, s.h-3)
	switch k.name {
	case "up":
		s.sel--
	case "down":
		s.sel++
	case "pgup":
		s.sel -= page
	case "pgdn":
		s.sel += page
	case "home":
		s.sel = 0
	case "end":
		s.sel = n - 1
	case "enter":
		if n > 0 {
			s.openDetail(s.snap.list[s.sel])
		}
	case "rune":
		if k.pasted {
			s.mode, s.input = inLine, []rune{k.r}
			break
		}
		switch {
		case k.r == 'q':
			return action{do: "quit"}
		case k.r == 'r':
			return action{do: "refresh"}
		case k.r == 'k':
			s.sel--
		case k.r == 'j':
			s.sel++
		case k.r == 'g':
			s.sel = 0
		case k.r == 'G':
			s.sel = n - 1
		case k.r == 'a' && n > 0:
			s.prompt(inAnswer, s.snap.list[s.sel])
		case k.r == 's' && n > 0:
			s.prompt(inSnooze, s.snap.list[s.sel])
		case k.r == 'A' || k.r >= '0' && k.r <= '9':
			s.mode, s.input, s.msg, s.msgBad = inLine, []rune{k.r}, "", false
		}
	}
	s.clamp()
	return action{}
}

func (s *screen) openDetail(e entry) { s.mode, s.target, s.scroll = inDetail, e, 0 }

func (s *screen) prompt(m mode, e entry) {
	s.back = inList
	if s.mode == inDetail {
		s.back = inDetail
	}
	s.mode, s.target, s.input, s.scroll, s.msg, s.msgBad = m, e, nil, 0, "", false
	if m == inAnswer {
		s.input = []rune(s.drafts[e.id])
	}
}

func (s *screen) detailKey(k key) action {
	switch {
	case k.name == "esc" || k.name == "backspace":
		s.mode = inList
	case k.name != "rune" || k.pasted:
		s.scrollKey(k)
	case k.r == 'q':
		return action{do: "quit"}
	case k.r == 'a':
		s.prompt(inAnswer, s.target)
	case k.r == 's':
		s.prompt(inSnooze, s.target)
	default:
		s.scrollKey(k)
	}
	return action{}
}

func (s *screen) scrollKey(k key) {
	page := max(1, s.h-3)
	switch {
	case k.name == "up" || k.r == 'k':
		s.scroll--
	case k.name == "down" || k.r == 'j':
		s.scroll++
	case k.name == "pgup" || k.r == 'b':
		s.scroll -= page
	case k.name == "pgdn" || k.r == ' ':
		s.scroll += page
	case k.name == "home" || k.r == 'g':
		s.scroll = 0
	case k.name == "end" || k.r == 'G':
		s.scroll = s.pages
	}
	s.scroll = max(0, min(s.scroll, s.pages))
}

// promptKey edits the line being typed, for inLine, inAnswer and inSnooze.
func (s *screen) promptKey(k key) action {
	switch k.name {
	case "rune":
		s.input = append(s.input, k.r)
	case "backspace":
		if len(s.input) == 0 {
			s.leavePrompt()
			break
		}
		s.input = s.input[:len(s.input)-1]
	case "ctrl-u":
		s.input = nil
	case "ctrl-w":
		t := strings.TrimRight(string(s.input), " ")
		s.input = []rune(t[:strings.LastIndex(t, " ")+1])
	case "esc":
		s.leavePrompt()
	case "enter":
		return s.enter(strings.TrimSpace(string(s.input)))
	default:
		if s.mode != inLine {
			s.scrollKey(k)
		}
	}
	return action{}
}

func (s *screen) leavePrompt() {
	if s.mode == inLine {
		s.back = inList
	}
	s.mode, s.input, s.scroll, s.msg, s.msgBad = s.back, nil, 0, "", false
}

func (s *screen) enter(text string) action {
	switch s.mode {
	case inLine:
		m := lineRe.FindStringSubmatch(text)
		if m == nil {
			s.say("type an id and the answer, such as 2314 yes", true)
			break
		}
		e, ok := s.snap.open["A-"+m[1]]
		if !ok {
			s.say("A-"+m[1]+" is not an open ask", true)
			break
		}
		s.back = inList
		if m[2] == "" {
			s.input = nil
			s.openDetail(e)
			break
		}
		s.confirm(e, m[2])
	case inAnswer:
		if text == "" {
			s.say("no answer typed", true)
			break
		}
		if m := dashRe.FindStringSubmatch(text); m != nil {
			if e, ok := s.snap.open["A-"+m[1]]; ok {
				s.back = inList
				s.confirm(e, m[2])
				break
			}
		}
		s.confirm(s.target, text)
	case inSnooze:
		if s.saving != "" {
			s.say("still saving "+s.saving+"; press Enter again", false)
			break
		}
		now, _ := time.ParseInLocation(time.DateOnly, s.snap.today, time.Local)
		day, err := parseDay(text, now)
		if err != nil {
			s.say(err.Error(), true)
			break
		}
		s.leavePrompt()
		s.saving = s.target.id
		return action{do: "snooze", id: s.target.id, text: day}
	}
	return action{}
}

func (s *screen) confirm(e entry, answer string) {
	s.mode, s.target, s.answer, s.scroll, s.input, s.msg, s.msgBad = inConfirm, e, answer, 0, nil, "", false
}

// line is one drawn line: plain text, no wider than the screen, and the
// terminal style it is drawn in.
type line struct{ text, style string }

const (
	plain   = "0"
	bold    = "1"
	dim     = "2"
	red     = "31"
	redBold = "1;31"
	yellow  = "33"
	green   = "1;32"
)

// render lays the screen out: never more than h lines, none wider than w.
func (s *screen) render() []line {
	var out []line
	switch {
	case s.tooSmall():
		out = []line{{"pane too small", bold}, {fmt.Sprintf("%d waiting", len(s.snap.list)), plain}}
	case s.mode == inList || s.mode == inLine:
		out = s.renderList()
	case s.mode == inDetail:
		out = s.renderDetail()
	default:
		out = s.renderPrompt()
	}
	out = out[:max(0, min(len(out), s.h))]
	for i := range out {
		out[i].text = cut(out[i].text, s.w)
	}
	return out
}

// message is the note above the bottom line, at most n lines of it.
func (s *screen) message(n int) []line {
	msg, style := s.msg, bold
	if s.msgBad {
		style = red
	}
	if msg == "" && s.saving != "" {
		msg = "saving " + s.saving + "…"
	}
	if msg == "" && s.readErr != "" {
		msg, style = "the last read failed: "+s.readErr, red
	}
	if msg == "" {
		return nil
	}
	return styled(clipLines(wrap(msg, s.w), n, s.w), style)
}

func styled(ls []string, style string) []line {
	out := make([]line, len(ls))
	for i, l := range ls {
		out[i] = line{l, style}
	}
	return out
}

// clipLines keeps the first n lines, ending the last in … when it cut any.
func clipLines(ls []string, n, w int) []string {
	if len(ls) <= n {
		return ls
	}
	if n < 1 {
		return nil
	}
	ls = slices.Clone(ls[:n])
	ls[n-1] = cut(ls[n-1], w-1) + "…"
	return ls
}

func (s *screen) header() line {
	late := 0
	for _, e := range s.snap.list {
		if e.due != "" && e.due < s.snap.today {
			late++
		}
	}
	counts := fmt.Sprintf("%d open, %d overdue", len(s.snap.list), late)
	if s.snap.snoozed > 0 {
		counts += fmt.Sprintf(", %d snoozed", s.snap.snoozed)
	}
	read := s.snap.at.Format("15:04")
	switch {
	case s.readErr != "" && s.snap.open == nil:
		return line{"NOT UPDATED: nothing read yet", redBold}
	case s.readErr != "" && s.snap.at.IsZero():
		return line{"NOT UPDATED, local copy · " + counts, redBold}
	case s.readErr != "":
		return line{"NOT UPDATED since " + read + " · " + counts, redBold}
	case s.snap.at.IsZero():
		return line{"NEEDS YOU  reading…", bold}
	}
	if t := "NEEDS YOU  " + counts + " · read " + read; width(t) <= s.w {
		return line{t, bold}
	}
	return line{counts + " · " + read, bold}
}

func (s *screen) renderList() []line {
	out := []line{s.header()}
	foot := s.message(max(1, (s.h-2)/3))
	keys := "enter open · a answer · s snooze · q quit"
	if s.mode == inLine {
		foot = append(foot, typed("> ", s.input, 2, s.w)...)
		keys = "enter next · esc cancel"
	}
	// At least one ask stays in view, whatever is said under it.
	if n := s.h - 3; len(foot) > n {
		foot = foot[len(foot)-n:]
	}
	n := len(s.snap.list)
	room := s.h - len(out) - len(foot) - 1
	switch {
	case s.sel < s.top:
		s.top = s.sel
	case s.sel >= s.top+room:
		s.top = s.sel - room + 1
	}
	s.top = max(0, min(s.top, n-room))
	if n == 0 && s.snap.open != nil {
		out = append(out, line{"Nothing is waiting on you.", plain})
	}
	idw, projw := 0, 0
	for _, e := range s.snap.list {
		idw, projw = max(idw, width(e.id)), max(projw, width(e.project))
	}
	projw = min(projw, 12)
	if s.w < 45 {
		projw = min(projw, 6)
	}
	end := min(n, s.top+room)
	for i := s.top; i < end; i++ {
		e, mark := s.snap.list[i], " "
		when, style := when(e.due, s.snap.today)
		if i == s.sel {
			mark, style = ">", style+";7"
		}
		text := e.text
		if a, ok := s.queued[e.id]; ok {
			text = "[answer queued: " + a + "] " + text
		}
		out = append(out, line{pad(mark+when+" "+pad(e.id, idw)+" "+pad(e.project, projw)+" "+text, s.w), style})
	}
	if hidden := n - (end - s.top); hidden > 0 {
		keys = fmt.Sprintf("+%d more ↑%d ↓%d · %s", hidden, s.top, n-end, keys)
	}
	return append(append(out, foot...), line{keys, dim})
}

// when is a due date in five columns, and its style.
func when(due, today string) (string, string) {
	switch {
	case due == "":
		return "  -  ", plain
	case due < today:
		return "late ", red
	case due == today:
		return "today", yellow
	}
	return pad(due[min(5, len(due)):], 5), plain
}

// typed is the line being typed, its last n lines, with a cursor.
func typed(prefix string, input []rune, n, w int) []line {
	ls := wrap(prefix+string(input)+"█", w)
	return styled(ls[max(0, len(ls)-n):], bold)
}

func (s *screen) renderDetail() []line {
	foot := s.message(max(1, (s.h-2)/3))
	if n := s.h - 3; len(foot) > n {
		foot = foot[:n]
	}
	all := strings.Split(strings.TrimSpace(s.target.body), "\n")
	out := styled(wrap(all[0], s.w)[:1], bold)
	ls := wrap(strings.TrimSpace(strings.Join(all[1:], "\n")), s.w)
	room := s.h - 2 - len(foot)
	part, pos := s.window(ls, room)
	out = append(append(out, styled(part, plain)...), foot...)
	return append(out, line{pos + "esc back · a answer · s snooze", dim})
}

// window is the part of ls in view, and where it is when not all of it fits.
func (s *screen) window(ls []string, room int) ([]string, string) {
	s.pages = max(0, len(ls)-room)
	s.scroll = max(0, min(s.scroll, s.pages))
	end := min(len(ls), s.scroll+room)
	if s.pages == 0 {
		return ls, ""
	}
	return ls[s.scroll:end], fmt.Sprintf("%d-%d of %d ↑↓ · ", s.scroll+1, end, len(ls))
}

// renderPrompt draws the question being answered or snoozed above what is
// typed, or the confirmation. The id is always the first line. The question
// scrolls while an answer is typed; at the confirmation the answer does.
func (s *screen) renderPrompt() []line {
	e, room := s.target, s.h-2
	head := map[mode]string{inAnswer: "Answer " + e.id, inSnooze: "Snooze " + e.id + " until", inConfirm: "Save as the answer to " + e.id + "?"}[s.mode]
	out := []line{{head + " · " + e.project, bold}}
	question := wrap(e.text, s.w)
	if s.mode == inConfirm {
		foot := s.message(1)
		if room < 3 {
			foot = nil
		}
		room -= len(foot)
		ans := wrap("> "+s.answer, s.w)
		q := clipLines(question, max(min(1, room-1), room-len(ans)), s.w)
		part, pos := s.window(ans, room-len(q))
		out = append(append(append(out, styled(q, plain)...), styled(part, green)...), foot...)
		return append(out, line{pos + "Enter saves · esc edits", dim})
	}
	keys := "enter next · esc cancel"
	if s.mode == inSnooze {
		keys = "2027-01-15, jan 15 or 3w · esc cancel"
	}
	foot := s.message(1)
	foot = append(foot, typed("> ", s.input, max(1, room-1-len(foot)), s.w)...)
	if len(foot) > room {
		foot = foot[len(foot)-room:]
	}
	part, pos := s.window(question, room-len(foot))
	out = append(append(out, styled(part, plain)...), foot...)
	return append(out, line{pos + keys, dim})
}
