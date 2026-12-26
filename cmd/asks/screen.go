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
	headline, why, undo             string
	advice, def                     string // why the first option, and what is taken with no answer
	asked, from                     string // when, and by which project, worktree and machine
	clarify                         string // what the person asked back, "" when nothing is outstanding
	hold                            bool
	opts                            []option // what a number key answers
	notes                           []string // its comments, dated
}

// snapshot is one read of the workspace.
type snapshot struct {
	list    []entry          // what is waiting, in the order it is gone through; those with their asker last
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
	inReview       // one ask whole, to answer and go on to the next
	inAnswer       // typing an answer to target
	inSnooze       // typing the date target is put off until
	inClarify      // typing what the person needs to know about target
	inFilter       // typing what the list is narrowed to
	inHelp         // every key
)

// screen is everything asks watch shows and the keys it is given. It does no
// input or output: key returns what to do, and render the lines to draw.
type screen struct {
	w, h int
	mode mode
	back mode // the list or the review a prompt returns to
	now  time.Time

	snap    snapshot
	readErr string
	items   []entry // snap.list without what is answered here and not saved yet, and only what matches filter
	filter  string
	sel     int // index in items; it follows the selected id across reads
	top     int

	run    []string          // the asks being gone through, by id
	did    map[string]string // what was done to them, by id
	unsent []unsent          // decided and not saved yet, oldest first
	past   []past            // answered or snoozed here, oldest first, still open to change
	last   key               // the last key, when it came, and whether this one repeats it
	lastAt time.Time
	again  bool
	seen   []bool // which lines of the ask on screen were drawn
	whole  bool   // all of them at once
	spans  [][2]int
	cur    int  // the marked choice, -1 when none is
	follow bool // the next render scrolls to it

	// target is the ask the review or a prompt is about.
	// It is copied when that view opens and never looked up again by
	// position, so a read that reorders the list cannot change it.
	target entry
	input  []rune
	scroll int
	pages  int // how far the last render could scroll

	msg     string
	msgBad  bool
	saving  string            // the ask being written, "" when idle
	write   action            // what is being written to it
	queued  map[string]string // answers in the spool, by id
	drafts  map[string]string // answers whose save failed, by id
	spooled map[string]bool   // asks answered here while the remote was down
}

func newScreen(w, h int) *screen {
	return &screen{w: w, h: h, queued: map[string]string{}, drafts: map[string]string{}, spooled: map[string]bool{}}
}

// action is what a key asks the caller to do.
type action struct {
	do       string // "", quit, refresh, answer, change, snooze or clarify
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
// place it had when that ask is gone. The ask on screen is not changed: its
// words are the ones being decided on.
func (s *screen) update(n snapshot) {
	if n.stale != "" {
		n.at = s.snap.at // the last time the remote was read
	}
	s.snap, s.readErr = n, n.stale
	for id := range s.queued {
		if _, open := n.open[id]; !open || n.spool == 0 {
			delete(s.queued, id)
		}
	}
	if s.mode != inList && s.mode != inLine && s.mode != inFilter {
		if _, open := n.open[s.target.id]; !open && s.settled(s.target.id) == "" {
			s.say(s.target.id+" was closed elsewhere", true)
		}
	}
	s.unsent = slices.DeleteFunc(s.unsent, func(u unsent) bool {
		_, open := n.open[u.id]
		open = open || s.settled(u.id) != "" || s.spooled[u.id] // closed by the answer this one changes
		if !open {
			s.say(u.id+" was closed elsewhere, and your "+u.do+" was not used: "+u.text, true)
			delete(s.did, u.id)
		}
		return !open
	})
	// A saved answer whose ask is open again was reopened by someone, and a
	// snooze that ended is back in the list.
	s.past = slices.DeleteFunc(s.past, func(p past) bool {
		_, open := n.open[p.id]
		back := slices.ContainsFunc(n.list, func(e entry) bool { return e.id == p.id })
		busy := s.pending(p.id) >= 0 || s.saving == p.id
		return !busy && (p.do == "answer" && open || p.do == "snooze" && (back || !open) || p.do == "")
	})
	s.relist()
	for _, e := range s.items {
		if s.run != nil && e.clarify == "" && !slices.Contains(s.run, e.id) {
			s.run = append(s.run, e.id)
		}
	}
	if n.note != "" {
		s.say(n.note, true)
	}
}

// relist takes what is decided here out of the list.
func (s *screen) relist() {
	id := ""
	if rows := s.rows(); s.sel < len(rows) {
		id = rows[s.sel].id
	}
	s.items = slices.DeleteFunc(slices.Clone(s.snap.list), func(e entry) bool {
		return e.id == s.saving || s.pending(e.id) >= 0 || !e.matches(s.filter)
	})
	// An ask just answered is among the past ones; the selection stays where
	// it was, on the next one to decide.
	if i := slices.IndexFunc(s.rows(), func(e entry) bool { return e.id == id }); i >= 0 && (i < len(s.items) || s.sel >= len(s.items)) {
		s.sel = i
	}
	s.clamp()
}

// rows is what the list shows: what is to decide, then what was answered or
// snoozed here, the latest first.
func (s *screen) rows() []entry {
	rows := slices.Clone(s.items)
	for _, p := range slices.Backward(s.past) {
		if p.matches(s.filter) {
			rows = append(rows, p.entry)
		}
	}
	return rows
}

// matches is whether every word of filter is in the ask's id, project or text.
func (e entry) matches(filter string) bool {
	all := strings.ToLower(e.id + " " + e.project + " " + e.headline + " " + e.text)
	return !slices.ContainsFunc(strings.Fields(strings.ToLower(filter)), func(w string) bool { return !strings.Contains(all, w) })
}

func (s *screen) clamp() { s.sel = max(0, min(s.sel, len(s.rows())-1)) }

// saved takes the outcome of a write. A settled ask leaves the list at once,
// before the next read; one whose answer went to the spool stays, marked.
func (s *screen) saved(a action, out string, err error) {
	s.saving = ""
	defer s.relist()
	if err != nil {
		delete(s.did, a.id)
		s.forget(a.id)
		switch a.do {
		case "answer", "change":
			s.drafts[a.id] = a.text
			s.say(a.id+" NOT saved: "+err.Error()+" (a brings your words back)", true)
		case "clarify":
			s.say(a.id+" NOT asked: "+err.Error(), true)
		default:
			s.say(a.id+" not snoozed: "+err.Error(), true)
		}
		s.relist()
		if s.mode == inList {
			s.sel = max(0, slices.IndexFunc(s.items, func(e entry) bool { return e.id == a.id }))
		}
		return
	}
	delete(s.drafts, a.id)
	spooled := strings.Contains(out, "spooled: ")
	bad := strings.Contains(out, onAnswerFailed) || strings.Contains(out, onClarifyFailed) || strings.Contains(out, "\nnot posted to ")
	// In the review what went well is not worth moving the question for.
	if bad || spooled || s.mode == inList || s.mode == inLine {
		s.say(strings.ReplaceAll(strings.TrimSpace(strings.TrimPrefix(out, "ok ")), "\n", " · "), bad)
	}
	if spooled {
		s.queued[a.id] = cleanLine(a.text)
		if a.do == "answer" || a.do == "change" {
			s.spooled[a.id] = true
		}
		s.past = slices.DeleteFunc(s.past, func(p past) bool { return p.id == a.id })
		return
	}
	if i := s.pastAt(a.id); i >= 0 {
		s.past[i].do, s.past[i].text = a.do, a.text
		if a.do == "change" {
			s.past[i].do = "answer"
		}
	}
	s.snap.list = slices.DeleteFunc(slices.Clone(s.snap.list), func(e entry) bool { return e.id == a.id })
	if a.do == "answer" || a.do == "change" {
		delete(s.snap.open, a.id)
	}
	if s.mode == inReview && s.target.id == a.id { // opened again to be looked at or changed
		s.sayPast()
	}
}

// lineRe is an id and an answer typed in one go: 2314 yes, A-2314 yes or
// A-2314: yes. The answer may be missing.
var lineRe = regexp.MustCompile(`^\s*(?:[aA]-?)?([0-9]+)(?:\s*:\s*|\s+|$)(.*)$`)

// dashRe is what is left of a-2314 yes once its a has opened the answer
// prompt.
var dashRe = regexp.MustCompile(`^-([0-9]+)(?:\s*:\s*|\s+)(.*\S)`)

func (s *screen) key(k key) action {
	s.again = k == s.last && s.now.Sub(s.lastAt) < repeatFor
	s.last, s.lastAt = k, s.now
	if a := s.press(k); a.do != "" {
		return a
	}
	return s.next()
}

func (s *screen) press(k key) action {
	if k.name == "ctrl-c" {
		return action{do: "quit"}
	}
	if s.tooSmall() {
		if k.name == "rune" && k.r == 'q' && !k.pasted && (s.mode == inList || s.mode == inReview) {
			return action{do: "quit"}
		}
		return action{}
	}
	if s.mode == inList || s.mode == inReview {
		if k.name == "esc" && s.msgBad && s.mode == inReview { // read the error first
			s.msg, s.msgBad = "", false
			return action{}
		}
		if k.name == "esc" || !s.msgBad {
			s.msg, s.msgBad = "", false
		}
	}
	switch s.mode {
	case inList:
		return s.listKey(k)
	case inReview:
		return s.reviewKey(k)
	case inHelp:
		s.mode = s.back
		return action{}
	case inFilter:
		s.filterKey(k)
		return action{}
	}
	return s.promptKey(k)
}

func (s *screen) listKey(k key) action {
	rows := s.rows()
	n := len(rows)
	page := max(1, s.h-3)
	switch k.name {
	case "up":
		s.sel--
	case "down":
		s.sel++
	case "pgup", "ctrl-u", "ctrl-b":
		s.sel -= page
	case "pgdn", "ctrl-d", "ctrl-f":
		s.sel += page
	case "home":
		s.sel = 0
	case "end":
		s.sel = n - 1
	case "enter", "right":
		if n > 0 && !s.again {
			s.review(rows[s.sel])
		}
	case "esc":
		s.filter = ""
		s.relist()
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
		case k.r == ' ':
			s.sel += page
		case k.r == 'l' && n > 0:
			s.review(rows[s.sel])
		case k.r == '/':
			s.mode, s.input = inFilter, []rune(s.filter)
		case k.r == 'g':
			s.sel = 0
		case k.r == 'G':
			s.sel = n - 1
		case k.r == 'a' && n > 0:
			s.prompt(inAnswer, rows[s.sel])
		case k.r == 's' && n > 0:
			s.prompt(inSnooze, rows[s.sel])
		case k.r == 'm' && n > 0:
			s.prompt(inClarify, rows[s.sel])
		case k.r == 'u':
			s.undo()
		case k.r == '?':
			s.back, s.mode = inList, inHelp
		case k.r == 'A' || k.r >= '0' && k.r <= '9':
			s.mode, s.input, s.msg, s.msgBad = inLine, []rune{k.r}, "", false
		}
	}
	s.clamp()
	return action{}
}

// filterKey narrows the list as it is typed. Enter keeps it, Esc drops it.
func (s *screen) filterKey(k key) {
	switch k.name {
	case "up":
		s.sel--
	case "down":
		s.sel++
	case "enter":
		s.mode, s.input = inList, nil
		return
	case "esc":
		s.mode, s.input = inList, nil
		s.filter = ""
	default:
		if k.name == "backspace" && len(s.input) == 0 {
			s.mode = inList
			return
		}
		s.edit(k)
		s.filter = string(s.input)
	}
	s.relist()
}

func (s *screen) prompt(m mode, e entry) {
	if m != inAnswer && s.settled(e.id) != "" {
		s.say(e.id+" is answered and saved: a or a choice changes the answer", false)
		return
	}
	s.back = inList
	if s.mode == inReview {
		s.back = inReview
	}
	s.mode, s.target, s.input, s.scroll, s.msg, s.msgBad = m, e, nil, 0, "", false
	if m == inAnswer {
		s.input = []rune(s.drafts[e.id])
		if now := s.answered(e.id); len(s.input) == 0 && !e.isChoice(now) {
			s.input = []rune(now)
		}
	}
}

func (s *screen) scrollKey(k key) {
	page := max(1, s.h-3)
	switch {
	case k.name == "up":
		s.scroll--
	case k.name == "down":
		s.scroll++
	case k.name == "pgup" || k.name == "ctrl-u" || k.name == "ctrl-b" || k.r == 'b':
		s.scroll -= page
	case k.name == "pgdn" || k.name == "ctrl-d" || k.name == "ctrl-f" || k.r == ' ':
		s.scroll += page
	case k.name == "home" || k.r == 'g':
		s.scroll = 0
	case k.name == "end" || k.r == 'G':
		s.scroll = s.pages
	}
	s.scroll = max(0, min(s.scroll, s.pages))
}

// edit changes the line being typed, and is whether k does that.
func (s *screen) edit(k key) bool {
	switch k.name {
	case "rune":
		s.input = append(s.input, k.r)
	case "backspace":
		s.input = s.input[:max(0, len(s.input)-1)]
	case "ctrl-u":
		s.input = nil
	case "ctrl-w":
		t := strings.TrimRight(string(s.input), " ")
		s.input = []rune(t[:strings.LastIndex(t, " ")+1])
	default:
		return false
	}
	return true
}

// promptKey is a key while a line is typed, for inLine and the prompts.
func (s *screen) promptKey(k key) action {
	if k.name == "backspace" && len(s.input) == 0 {
		s.leavePrompt()
		return action{}
	}
	if s.edit(k) {
		return action{}
	}
	switch k.name {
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
	if text := strings.TrimSpace(string(s.input)); s.mode == inAnswer && text != "" {
		s.drafts[s.target.id] = text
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
		e, ok := s.lookup("A-" + m[1])
		if !ok {
			s.say("A-"+m[1]+" is not an open ask", true)
			break
		}
		s.back = inList
		if m[2] == "" {
			s.input = nil
			s.review(e)
			break
		}
		s.target = e
		s.send("answer", m[2])
	case inAnswer:
		if text == "" {
			s.say("no answer typed", true)
			break
		}
		// a-2314 yes typed in the list has opened the answer to the
		// selected ask with its a. It can also be an answer, as in -1 day.
		if m := dashRe.FindStringSubmatch(text); m != nil && s.back == inList {
			if _, ok := s.lookup("A-" + m[1]); ok {
				s.say("to answer A-"+m[1]+", esc and type "+m[1]+" "+m[2]+"; to answer "+s.target.id+", begin with a word", true)
				break
			}
		}
		s.send("answer", s.target.ownWords(text))
	case inClarify:
		if text == "" {
			text = stillNeeded
		}
		s.send("clarify", text)
	case inSnooze:
		if text == "" {
			text = "tomorrow"
		}
		now, _ := time.ParseInLocation(time.DateOnly, s.snap.today, time.Local)
		day, err := parseDay(text, now)
		if err != nil {
			s.say(err.Error(), true)
			break
		}
		s.send("snooze", day)
	}
	return action{}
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
)

// render lays the screen out: never more than h lines, none wider than w.
func (s *screen) render() []line {
	var out []line
	switch {
	case s.tooSmall():
		out = []line{{"pane too small", bold}, {fmt.Sprintf("%d waiting", len(s.items)), plain}}
	case s.mode == inList || s.mode == inLine || s.mode == inFilter:
		out = s.renderList()
	case s.mode == inReview:
		out = s.renderReview()
	case s.mode == inHelp:
		out = append(styled(clipLines(wrap(helpText, s.w), s.h-1, s.w), plain), line{"any key goes back", dim})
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
	if n := len(s.unsent); msg == "" && n > 0 && s.mode == inList {
		u := s.unsent[n-1]
		e, _ := s.lookup(u.id)
		did := map[string]string{"answer": "answered", "change": "changed to", "snooze": "snoozed until", "clarify": "asked back"}[u.do]
		msg = fmt.Sprintf("%s %s · %s: %s · u undoes", u.id, cut(e.title(), 40), did, cleanLine(u.text))
		if n > 1 {
			msg += fmt.Sprintf(" · %d not saved yet", n)
		}
	} else if msg == "" && s.saving != "" && s.mode != inReview {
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
	ls[n-1] = strings.TrimSuffix(cut(ls[n-1], w-1), "…") + "…"
	return ls
}

func (s *screen) header() line {
	late, asker := 0, 0
	for _, e := range s.items {
		if e.clarify != "" {
			asker++
		} else if e.due != "" && e.due < s.snap.today {
			late++
		}
	}
	counts := fmt.Sprintf("%d open, %d overdue", len(s.items)-asker, late)
	if asker > 0 {
		counts += fmt.Sprintf(", %d with the asker", asker)
	}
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
	keys := fitKeys([]string{"enter review", "a answer", "/ find", "s snooze", "q quit"}, s.w)
	if s.mode == inFilter {
		foot = append(foot, typed("/", s.input, 1, s.w)...)
		keys = "enter keeps it · esc shows all"
	} else if s.filter != "" {
		foot = append(foot, line{cut("/"+s.filter+" · esc shows all", s.w), bold})
	}
	if s.mode == inLine {
		foot = append(foot, typed("> ", s.input, 2, s.w)...)
		keys = "enter answers · esc cancel"
	}
	// At least one ask stays in view, whatever is said under it.
	if n := s.h - 3; len(foot) > n {
		foot = foot[len(foot)-n:]
	}
	rows := s.rows()
	n := len(rows)
	room := s.h - len(out) - len(foot) - 1
	if len(s.items) == 0 {
		switch {
		case s.filter != "" && n == 0:
			out = append(out, line{"Nothing matches.", plain})
			room--
		case s.filter == "" && s.snap.open != nil:
			out = append(out, line{"Nothing is waiting on you.", plain})
			room--
		}
	}
	room = max(0, room)
	switch {
	case s.sel < s.top:
		s.top = s.sel
	case s.sel >= s.top+room:
		s.top = s.sel - room + 1
	}
	s.top = max(0, min(s.top, n-room))
	idw := 0
	for _, e := range rows {
		idw = max(idw, width(e.id)-2)
	}
	end := min(n, s.top+room)
	for i := s.top; i < end; i++ {
		e, mark := rows[i], " "
		when, style := when(e, s.snap.today)
		done := i >= len(s.items)
		if done {
			when, style = "done ", dim
		}
		if i == s.sel {
			mark, style = ">", style+";7"
		}
		text := e.title()
		if done {
			text = "[" + cut(cleanLine(s.decision(e.id)), 30) + "] " + text
		}
		if a, ok := s.queued[e.id]; ok {
			text = "[answer queued: " + a + "] " + text
		}
		// Asks of one project follow each other, so only the first names it.
		if i == s.top || i == len(s.items) || rows[i-1].project != e.project {
			text = e.project + ": " + text
		} else {
			text = "· " + text
		}
		out = append(out, line{pad(mark+when+" "+pad(e.id[2:], idw)+" "+text, s.w), style})
	}
	if hidden := n - (end - s.top); hidden > 0 && s.mode == inList {
		keys = fitKeys([]string{fmt.Sprintf("+%d more ↑%d ↓%d", hidden, s.top, n-end), "enter review", "a answer", "/ find", "s snooze", "q quit"}, s.w)
	}
	return append(append(out, foot...), line{keys, dim})
}

// when is an ask's due date in five columns, and its style.
func when(e entry, today string) (string, string) {
	due := e.due
	switch {
	case e.clarify != "":
		return "asker", dim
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

// window is the part of ls in view, and where it is when not all of it fits.
func (s *screen) window(ls []string, room int) ([]string, string) {
	from, to := s.view(len(ls), room)
	if s.pages == 0 {
		return ls, ""
	}
	return ls[from:to], fmt.Sprintf("%d-%d of %d ↑↓ · ", from+1, to, len(ls))
}

// view keeps the scroll inside n lines shown room at a time, and is the
// range of them in view.
func (s *screen) view(n, room int) (int, int) {
	s.pages = max(0, n-room)
	s.scroll = max(0, min(s.scroll, s.pages))
	return s.scroll, min(n, s.scroll+room)
}

// renderPrompt draws the question being answered or snoozed above what is
// typed. The id is always the first line. The question scrolls.
func (s *screen) renderPrompt() []line {
	e, room := s.target, s.h-2
	head := map[mode]string{inAnswer: "Answer " + e.id, inSnooze: "Snooze " + e.id + " until", inClarify: "What do you need to know about " + e.id + "?"}[s.mode]
	out := []line{{head + " · " + e.project, bold}}
	var question []string
	ls, _ := s.doc(false)
	for _, l := range ls {
		question = append(question, l.text)
	}
	keys := "enter answers · esc keeps a draft"
	switch {
	case s.mode == inSnooze:
		keys = "enter: tomorrow, or type 3w, jan 15 · esc cancel"
		if e.def != "" && !e.hold {
			keys = "enter: tomorrow, or 3w, jan 15 · no default before then"
		}
	case s.mode == inClarify:
		keys = "enter asks " + e.project + "; alone: is this still needed? · esc cancel"
	case s.back == inReview && len(e.opts) > 0:
		keys = `enter answers · "1 but …" adds to choice 1 · esc keeps a draft`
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
