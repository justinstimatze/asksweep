package main

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	// undoFor is how long an answer waits before it is saved: a mistake is
	// often noticed only a question or two later.
	undoFor = 2 * time.Minute
	// repeatFor is the gap under which the same key again is the keyboard
	// repeating it, not a finger: repeats come every 25 to 50 ms, and nobody
	// taps that fast.
	repeatFor = 70 * time.Millisecond
)

// stillNeeded is what Enter alone asks back: an ask can be settled elsewhere
// long before the person gets to it.
const stillNeeded = "Is this still needed? Check now: drop it if it is settled, or reply with what changed"

// unsent is an answer, a snooze or a question back that is not saved yet.
type unsent struct {
	action
	at time.Time // when it is saved
}

// past is an ask answered or snoozed here. do and text are what is saved,
// "" while its first answer waits in unsent.
type past struct {
	entry
	do, text string
}

// pastMax is how many of them the list keeps.
const pastMax = 20

func (s *screen) pastAt(id string) int {
	return slices.IndexFunc(s.past, func(p past) bool { return p.id == id })
}

// remember keeps e in the list after it is decided, as its latest.
func (s *screen) remember(e entry) {
	p := past{entry: e}
	if i := s.pastAt(e.id); i >= 0 {
		p = s.past[i]
		s.past = slices.Delete(s.past, i, i+1)
	}
	s.past = append(s.past, p)
	for i := 0; len(s.past) > pastMax && i < len(s.past); {
		if id := s.past[i].id; s.pending(id) >= 0 || s.saving == id {
			i++
			continue
		}
		s.past = slices.Delete(s.past, i, i+1)
	}
}

// forget drops an ask nothing is saved for, after an undo or a failed save.
func (s *screen) forget(id string) {
	if s.saving == id {
		return
	}
	s.past = slices.DeleteFunc(s.past, func(p past) bool { return p.id == id && p.do == "" })
}

// settled is the saved answer that closed the ask, "" when there is none.
func (s *screen) settled(id string) string {
	if i := s.pastAt(id); i >= 0 && s.past[i].do == "answer" {
		return s.past[i].text
	}
	return ""
}

// answered is the person's answer to the ask, saved or not.
func (s *screen) answered(id string) string {
	if i := s.pending(id); i >= 0 {
		if do := s.unsent[i].do; do != "answer" && do != "change" {
			return ""
		}
		return s.unsent[i].text
	}
	if s.saving == id && (s.write.do == "answer" || s.write.do == "change") {
		return s.write.text
	}
	return s.settled(id)
}

// decision is what was decided about a past ask, in a few words.
func (s *screen) decision(id string) string {
	do, text := "", ""
	if i := s.pending(id); i >= 0 {
		do, text = s.unsent[i].do, s.unsent[i].text
	} else if s.saving == id {
		do, text = s.write.do, s.write.text
	} else if i := s.pastAt(id); i >= 0 {
		do, text = s.past[i].do, s.past[i].text
	}
	if do == "snooze" {
		return "until " + text
	}
	return text
}

// lookup is an ask that can be answered: an open one, or one answered here.
func (s *screen) lookup(id string) (entry, bool) {
	if e, ok := s.snap.open[id]; ok {
		return e, true
	}
	if i := s.pastAt(id); i >= 0 {
		return s.past[i].entry, true
	}
	return entry{}, false
}

func (e entry) isChoice(text string) bool {
	return slices.ContainsFunc(e.opts, func(o option) bool { return o.answer() == text })
}

// sayPast says what was decided about the ask on screen.
func (s *screen) sayPast() {
	i, was := s.pending(s.target.id), s.decision(s.target.id)
	switch {
	case i >= 0:
		s.say("your answer, not saved yet: "+was+" · choose again or a changes it, u takes it back", false)
	case s.saving == s.target.id:
		s.say("saving your answer: "+was, false)
	case was != "":
		s.say("your answer, saved: "+was+" · choose again or a changes it", false)
	}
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
	for _, p := range s.past { // ← reaches them
		if p.matches(s.filter) {
			s.run = append(s.run, p.id)
		}
	}
	for _, o := range s.items {
		if (o.clarify == "" || o.id == e.id) && !slices.Contains(s.run, o.id) {
			s.run = append(s.run, o.id)
		}
	}
	if !slices.Contains(s.run, e.id) { // a snoozed one, opened by its id
		s.run = append([]string{e.id}, s.run...)
	}
	s.show(e)
}

func (s *screen) show(e entry) {
	s.mode, s.target, s.scroll, s.seen, s.whole, s.msg, s.msgBad = inReview, e, 0, nil, false, "", false
	// Enter takes the recommendation. With none, or on a held ask, a choice
	// has to be moved to first.
	s.cur, s.follow = -1, false
	if none, _ := noAdvice(e.advice); len(e.opts) > 0 && e.advice != "" && !none && !e.hold {
		s.cur = 0
	}
	if now := s.answered(e.id); now != "" { // mark what was answered
		s.cur = slices.IndexFunc(e.opts, func(o option) bool { return o.answer() == now })
		s.follow = s.cur >= 0
	}
	s.sayPast()
}

func (s *screen) pending(id string) int {
	return slices.IndexFunc(s.unsent, func(u unsent) bool { return u.id == id })
}

func (s *screen) toList() {
	s.mode = inList
	if i := slices.IndexFunc(s.rows(), func(e entry) bool { return e.id == s.target.id }); i >= 0 {
		s.sel = i
	}
}

// step goes to the next ask of the run still to decide, or with d -1 to the
// one before, one answered here included. After the last it goes
// back to the list and says how it went.
func (s *screen) step(d int) {
	for i := slices.Index(s.run, s.target.id) + d; i >= 0 && i < len(s.run); i += d {
		id := s.run[i]
		e, ok := s.lookup(id)
		todo := e.clarify == "" && s.queued[id] == "" && slices.ContainsFunc(s.items, func(e entry) bool { return e.id == id })
		if ok && (todo || d < 0 && s.pastAt(id) >= 0) {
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

// send queues what was decided about the target. It can be undone for
// undoFor. From the review, the next ask opens.
func (s *screen) send(do, text string) {
	was := s.settled(s.target.id)
	if was != "" && do == "answer" {
		do = "change"
	}
	u := unsent{action{do: do, id: s.target.id, text: text}, s.now.Add(undoFor)}
	s.unsent = slices.DeleteFunc(s.unsent, func(o unsent) bool { return o.id == u.id })
	if was == "" || was != text { // the saved answer again changes nothing
		s.unsent = append(s.unsent, u)
	}
	if do != "clarify" {
		s.remember(s.target)
	}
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
	// The write before it may have closed the ask since this was decided.
	if a.do == "answer" && (s.settled(a.id) != "" || s.spooled[a.id]) {
		a.do = "change"
	}
	s.saving, s.write = a.id, a
	return a
}

// undo takes back the last thing not saved yet and opens its ask again.
func (s *screen) undo() {
	n := len(s.unsent)
	switch {
	case s.again:
		return
	case n == 0 && len(s.past) > 0:
		s.say(s.past[len(s.past)-1].id+" is saved already: open it to change the answer", false)
		return
	case n == 0:
		s.say("nothing to undo", false)
		return
	}
	u := s.unsent[n-1]
	s.unsent = s.unsent[:n-1]
	e, _ := s.lookup(u.id)
	s.forget(u.id)
	if (u.do == "answer" || u.do == "change") && !e.isChoice(u.text) {
		s.drafts[u.id] = u.text
	}
	s.relist()
	if slices.Contains(s.run, u.id) {
		delete(s.did, u.id)
		s.show(e)
	} else {
		s.review(e)
	}
	if was := s.answered(u.id); was != "" {
		s.say("taken back, your answer stays: "+was, false)
		return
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
	case k.name == "right" || k.name == "tab" || k.r == 'l' || k.r == 'n':
		s.step(1)
	case k.name == "left" || k.name == "shift-tab" || k.r == 'h' || k.r == 'p':
		s.step(-1)
	case k.name == "down" || k.r == 'j':
		s.move(1)
	case k.name == "up" || k.r == 'k':
		s.move(-1)
	case k.name == "enter":
		switch {
		case s.cur >= 0:
			s.choose(s.cur)
		case len(s.target.opts) == 0:
			s.prompt(inAnswer, s.target)
		default:
			s.say("↑ ↓ to a choice first, or press its number", false)
		}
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

// move goes to the next choice, or the one before. Past the last one, and
// where there are none, it scrolls.
func (s *screen) move(d int) {
	switch to := s.cur + d; {
	case to >= len(s.target.opts) || to < 0 && s.cur >= 0 || len(s.target.opts) == 0:
		s.scroll = max(0, min(s.scroll+d, s.pages))
	default:
		if s.cur < 0 && d < 0 {
			to = len(s.target.opts) - 1
		}
		s.cur, s.follow = to, true
	}
}

// choose answers with choice i, once what it does has been on the screen.
// Until then it shows that.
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
	if s.again { // the keyboard repeating the key that answered the last one
		return
	}
	if from := s.unread(i); from >= 0 {
		s.cur, s.scroll = i, from
		s.say(fmt.Sprintf("this is what it does: Enter or %d again chooses it", i+1), false)
		return
	}
	s.back = inReview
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
		style := bold
		if i == s.cur && s.mode == inReview {
			style += ";7"
		}
		add("", label, style)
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
	if s.follow && s.cur < len(spans) {
		s.scroll = max(min(s.scroll, spans[s.cur][0]), min(spans[s.cur][0], spans[s.cur][1]-room))
	}
	s.follow = false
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
		keys = append(keys, "enter or 1 choose")
	default:
		keys = append(keys, fmt.Sprintf("↑↓ enter or 1-%d choose", n))
	}
	keys = append(keys, "a words", "← → asks", "m ask more", "s snooze", "esc list")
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

const helpText = `↑ ↓ j k move · enter opens an ask, then takes the marked choice · 1-5 choose
← → h l tab: the ask before or after · esc back · space, pgup, pgdn scroll · g G ends
/ finds asks by project, id or word · 2314 yes answers A-2314 · r read again · q quit
a own words; "1 but after Friday" adds to choice 1
m ask for more, or enter alone: is this still needed? The ask waits for whoever asked
s snooze: 3w, jan 15, or enter alone for tomorrow
u undo the last, then the one before; each is saved after two minutes
done asks stay at the end of the list: open one, or press ←, to change its answer
HELD asks can't be undone, spend money or touch security: nothing is marked at first`
