package main

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	// undoFor is how long an answer given in the review waits before it is
	// saved: a mistake is often noticed only a question or two later.
	undoFor = 2 * time.Minute
	// readFor is how long a question must have been open before a key
	// chooses, and stillFor how long a key must have been up before it
	// chooses again: a held key starts repeating after half a second.
	readFor  = 400 * time.Millisecond
	stillFor = time.Second
)

// unsent is an answer, a snooze or a question back that is not saved yet.
type unsent struct {
	action
	at time.Time // when it is saved
}

func (e entry) title() string { return headlineOf(e.headline, e.text) }

func (o option) answer() string {
	if o.Effect == "" {
		return o.Label
	}
	return o.Label + ": " + o.Effect
}

// review opens e, and fixes the run it is part of: every ask to decide, in
// the list's order. Asks filed later join its end, so nothing moves under
// the person while they go through it.
func (s *screen) review(e entry) {
	s.run, s.did = nil, map[string]string{}
	for _, o := range s.items {
		if o.clarify == "" || o.id == e.id {
			s.run = append(s.run, o.id)
		}
	}
	if !slices.Contains(s.run, e.id) { // a snoozed one, opened by its id
		s.run = append([]string{e.id}, s.run...)
	}
	s.show(e)
}

func (s *screen) show(e entry) {
	s.mode, s.target, s.scroll, s.seen, s.whole, s.opened, s.msg, s.msgBad = inReview, e, 0, nil, false, s.now, "", false
	if i := s.pending(e.id); i >= 0 {
		s.say("your answer, not saved yet: "+s.unsent[i].text+" (u undoes it)", false)
	}
}

func (s *screen) pending(id string) int {
	return slices.IndexFunc(s.unsent, func(u unsent) bool { return u.id == id })
}

func (s *screen) toList() {
	s.mode = inList
	if i := slices.IndexFunc(s.items, func(e entry) bool { return e.id == s.target.id }); i >= 0 {
		s.sel = i
	}
}

// step goes to the next ask of the run still to decide, or with d -1 to the
// one before, one with an unsaved answer included. After the last it goes
// back to the list and says how it went.
func (s *screen) step(d int) {
	for i := slices.Index(s.run, s.target.id) + d; i >= 0 && i < len(s.run); i += d {
		id := s.run[i]
		e, ok := s.snap.open[id]
		todo := e.clarify == "" && s.queued[id] == "" && slices.ContainsFunc(s.items, func(e entry) bool { return e.id == id })
		if ok && (todo || d < 0 && s.pending(id) >= 0) {
			s.show(e)
			return
		}
	}
	if d < 0 {
		s.say("nothing before this one", false)
		return
	}
	s.toList()
	n := map[string]int{}
	for _, do := range s.did {
		n[do]++
	}
	left := 0
	for _, e := range s.items {
		if e.clarify == "" {
			left++
		}
	}
	msg := fmt.Sprintf("End of the list: %d answered", n["answer"])
	if n["snooze"] > 0 {
		msg += fmt.Sprintf(", %d snoozed", n["snooze"])
	}
	if n["clarify"] > 0 {
		msg += fmt.Sprintf(", %d asked back", n["clarify"])
	}
	msg += fmt.Sprintf(", %d left", left)
	if len(s.unsent) > 0 {
		msg += " · u undoes the last"
	}
	s.say(msg, false)
}

// send queues what was decided about the target. From the review it can be
// undone for undoFor, and the next ask opens.
func (s *screen) send(do, text string) {
	u := unsent{action{do: do, id: s.target.id, text: text}, s.now}
	if s.back == inReview {
		u.at = s.now.Add(undoFor)
	}
	s.unsent = append(slices.DeleteFunc(s.unsent, func(o unsent) bool { return o.id == u.id }), u)
	delete(s.drafts, u.id)
	s.relist()
	s.input, s.scroll, s.msg, s.msgBad = nil, 0, "", false
	s.mode = s.back
	if s.back == inReview {
		s.did[u.id] = do
		s.step(1)
	}
}

// next is the queued write that is due, once the one before it has ended.
func (s *screen) next() action {
	i := slices.IndexFunc(s.unsent, func(u unsent) bool { return !u.at.After(s.now) })
	if s.saving != "" || i < 0 {
		return action{}
	}
	a := s.unsent[i].action
	s.unsent = slices.Delete(s.unsent, i, i+1)
	s.saving = a.id
	return a
}

// undo takes back the last thing not saved yet and opens its ask again.
func (s *screen) undo() {
	n := len(s.unsent)
	switch {
	case s.again:
		return
	case n == 0 && s.sent != "":
		s.say("nothing to undo: "+s.sent+" is saved already", false)
		return
	case n == 0:
		s.say("nothing to undo", false)
		return
	}
	u := s.unsent[n-1]
	s.unsent = s.unsent[:n-1]
	e := s.snap.open[u.id]
	if u.do == "answer" && !slices.ContainsFunc(e.opts, func(o option) bool { return o.answer() == u.text }) {
		s.drafts[u.id] = u.text
	}
	s.relist()
	if slices.Contains(s.run, u.id) {
		delete(s.did, u.id)
		s.show(e)
	} else {
		s.review(e)
	}
	s.say("taken back, nothing was saved", false)
}

func (s *screen) reviewKey(k key) action {
	if k.pasted {
		return action{}
	}
	switch {
	case k.name == "esc" || k.name == "backspace" || k.r == 'q':
		s.toList()
	case k.name == "right":
		s.step(1)
	case k.name == "left":
		s.step(-1)
	case k.r == 'a':
		s.prompt(inAnswer, s.target)
	case k.r == 's':
		s.prompt(inSnooze, s.target)
	case k.r == 'm':
		s.prompt(inClarify, s.target)
	case k.r == 'u':
		s.undo()
	case k.r == '?':
		s.back, s.mode = inReview, inHelp
	case k.r >= '0' && k.r <= '9':
		s.choose(int(k.r - '1'))
	default:
		s.scrollKey(k)
	}
	return action{}
}

// tooSoon is whether a key that chooses came from a finger still on it, or
// from before the question could have been read.
func (s *screen) tooSoon() bool { return s.again || s.now.Sub(s.opened) < readFor }

// choose answers with choice i, once what it does has been on the screen,
// and for a held ask everything there is to read. Until then it shows that.
func (s *screen) choose(i int) {
	e := s.target
	if i < 0 || i >= len(e.opts) {
		if len(e.opts) == 0 {
			s.say("no choices were filed: a types an answer, m asks for more", false)
		} else {
			s.say(fmt.Sprintf("there is no choice %d", i+1), false)
		}
		return
	}
	if s.tooSoon() {
		s.say(fmt.Sprintf("too fast, nothing chosen: press %d again", i+1), false)
		return
	}
	if from := s.unread(i); from >= 0 {
		s.scroll = from
		s.say(fmt.Sprintf("read on, then press %d", i+1), false)
		return
	}
	s.back = inReview
	if e.hold {
		s.confirm(e, e.opts[i].answer())
		s.picked = true
		return
	}
	s.send("answer", e.opts[i].answer())
}

// unread is the first line that must be seen before choice i counts, -1
// when all of them were.
func (s *screen) unread(i int) int {
	o := s.target.opts[i]
	from, to := 0, len(s.seen)
	switch {
	case s.whole:
		return -1
	case s.target.hold:
	case o.Effect == "" && width(o.Label) <= 12: // the row above the keys shows it whole
		return -1
	case i < len(s.spans):
		from, to = s.spans[i][0], s.spans[i][1]
	}
	if s.seen == nil { // not drawn yet
		return 0
	}
	for l := from; l < to; l++ {
		if !s.seen[l] {
			return l
		}
	}
	return -1
}

var butRe = regexp.MustCompile(`^([1-9])[.,:;]?\s+(but\b.*)$`)

// ownWords is a typed answer; "1 but after Friday" is choice 1 with that added.
func (e entry) ownWords(text string) string {
	if m := butRe.FindStringSubmatch(text); m != nil && int(m[1][0]-'1') < len(e.opts) {
		return e.opts[m[1][0]-'1'].Label + ", " + m[2]
	}
	return text
}

// doc is everything there is to know about the target, and which lines each
// choice takes. gaps puts blank lines between its parts.
func (s *screen) doc(gaps bool) (ls []line, spans [][2]int) {
	e, w := s.target, min(s.w, 100)
	add := func(indent, text, style string) {
		for _, l := range wrap(text, w-len(indent)) {
			ls = append(ls, line{indent + l, style})
		}
	}
	gap := func() {
		if gaps {
			ls = append(ls, line{"", plain})
		}
	}
	if e.headline != "" {
		add("", e.headline, bold)
		gap()
	}
	add("", e.text, plain)
	for _, n := range e.notes {
		add("", n, yellow)
	}
	gap()
	if e.why != "" {
		add("", "Why: "+e.why, plain)
	}
	undo := e.undo
	if undo == "" {
		undo = "not said"
	}
	add("", "Undo: "+undo, plain)
	if _, asked := s.reviewHead(); !asked {
		add("", "Asked "+e.asked+" by "+e.from, plain)
	}
	gap()
	none, why := noAdvice(e.advice)
	for i, o := range e.opts {
		from := len(ls)
		label := fmt.Sprintf("%d %s", i+1, o.Label)
		if i == 0 && e.advice != "" && !none {
			label += " (recommended)"
		}
		if e.def != "" && strings.EqualFold(o.Label, e.def) {
			switch {
			case e.hold:
				label += " (default, never taken by itself)"
			case e.due != "":
				label += " (default, taken after " + e.due[min(5, len(e.due)):] + ")"
			default:
				label += " (default)"
			}
		}
		add("", label, bold)
		if o.Effect != "" {
			add("  ", o.Effect, plain)
		}
		spans = append(spans, [2]int{from, len(ls)})
	}
	if none {
		add("", "No recommendation: "+why, plain)
	} else if e.advice != "" {
		add("", "Recommended: "+why, plain)
	}
	return ls, spans
}

// noAdvice is whether the asker recommends nothing, and the reason given.
func noAdvice(advice string) (bool, string) {
	if head, rest, ok := strings.Cut(advice, ":"); ok && strings.EqualFold(strings.TrimSpace(head), "none") {
		return true, strings.TrimSpace(rest)
	}
	return false, advice
}

// reviewHead is the first line but for the undo note, whose place it leaves
// free, and whether it had room to say who asked and when.
func (s *screen) reviewHead() (string, bool) {
	e := s.target
	head := fmt.Sprintf("%d/%d %s %s", slices.Index(s.run, e.id)+1, len(s.run), e.project, e.id)
	switch day := e.due[min(5, len(e.due)):]; {
	case e.clarify != "":
		head += " · with its asker"
	case e.due == "":
	case e.due < s.snap.today:
		head += " · late " + day
	case e.due == s.snap.today:
		head += " · due today"
	default:
		head += " · due " + day
	}
	if e.hold {
		head += " · HELD"
	}
	asked := head + " · asked " + e.asked[min(5, len(e.asked)):]
	if e.from != e.project {
		asked += " by " + e.from
	}
	if width(asked)+14 <= s.w {
		return asked, true
	}
	return head, false
}

func (s *screen) renderReview() []line {
	head, _ := s.reviewHead()
	if n := len(s.unsent); n > 0 {
		u := s.unsent[n-1]
		note := u.id + " " + cut(cleanLine(u.text), 30) + " · u undoes"
		if width(head)+width(note)+3 > s.w {
			note = "u undoes " + u.id[2:]
		}
		head = pad(head, s.w-width(note)-1) + " " + note
	}
	out := []line{{head, bold}}
	var foot []line
	if s.msg != "" || s.readErr != "" {
		foot = s.message(max(1, (s.h-2)/4))
	}
	room := s.h - 2 - len(foot)
	ls, spans := s.doc(true)
	if len(ls) > room {
		ls, spans = s.doc(false)
	}
	if len(ls) > room && len(s.target.opts) > 0 && s.h > 4 {
		foot = append([]line{{s.labels(), bold}}, foot...)
		room--
	}
	from, to := s.view(len(ls), room)
	s.spans = spans
	if s.pages == 0 {
		s.whole = true
	}
	if len(s.seen) != len(ls) {
		s.seen = make([]bool, len(ls))
	}
	for i := from; i < to; i++ {
		s.seen[i] = true
	}
	out = append(append(out, ls[from:to]...), foot...)
	for len(out) < s.h-1 { // the keys stay on the last line
		out = append(out, line{"", plain})
	}
	return append(out, line{s.reviewKeys(len(ls) - to), dim})
}

// labels is every choice on one line, each cut to its share when needed.
func (s *screen) labels() string {
	var all, short []string
	n := len(s.target.opts)
	for i, o := range s.target.opts {
		l := fmt.Sprintf("%d %s", i+1, o.Label)
		all, short = append(all, l), append(short, cut(l, (s.w-2*(n-1))/n))
	}
	if l := strings.Join(all, "  "); width(l) <= s.w {
		return l
	}
	return strings.Join(short, "  ")
}

func (s *screen) reviewKeys(more int) string {
	var keys []string
	if more > 0 {
		keys = append(keys, fmt.Sprintf("space: %d more", more))
	}
	switch n := len(s.target.opts); n {
	case 0:
	case 1:
		keys = append(keys, "1 choose")
	default:
		keys = append(keys, fmt.Sprintf("1-%d choose", n))
	}
	keys = append(keys, "a words", "m ask more", "s snooze", "→ skip", "← back", "esc list")
	return fitKeys(keys, s.w)
}

// fitKeys joins as many of keys as fit in w before "? keys", which lists all.
func fitKeys(keys []string, w int) string {
	out := ""
	for _, k := range keys {
		if width(out+k+" · ? keys") > w {
			break
		}
		out += k + " · "
	}
	return out + "? keys"
}

const helpText = `list: enter review from here · a answer · 2314 yes answers A-2314 · r read again · q quit
review: 1-5 choose and go on · → skip · ← back · space ↑ ↓ read on · esc list
a own words; "1 but after Friday" adds to choice 1
m ask for more: it goes to whoever asked, and the ask waits for them
s snooze: 3w, jan 15, or enter alone for tomorrow
u undo the last, for two minutes after each
HELD asks can't be undone, spend money or touch security: enter confirms`
