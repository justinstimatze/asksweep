package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func ent(n int, project, due, text string) entry {
	id := fmt.Sprintf("A-%d", n)
	return entry{id: id, project: project, due: due, text: text, why: strings.TrimSpace(strings.Repeat("the release waits ", 30)), asked: "2026-12-19", from: project}
}

func snap(es ...entry) snapshot {
	n := snapshot{list: es, open: map[string]entry{}, today: "2026-12-23", at: time.Date(2026, 12, 23, 14, 2, 0, 0, time.Local)}
	for _, e := range es {
		n.open[e.id] = e
	}
	return n
}

// twelve is a list longer than the panes the tests draw, with wide and long text.
func twelve() []entry {
	es := []entry{ent(2314, "harbor", "2026-12-20", "Postgres or SQLite for the job queue on the small box, given that SQLite takes one writer?"),
		ent(7, "a-project-with-a-long-name", "2026-12-23", "日本語の質問です。どちらのデータベースを使いますか？今日中に決めてください 🚀🚀🚀🚀🚀🚀🚀🚀")}
	for i := range 10 {
		es = append(es, ent(20+i, "orchard", fmt.Sprintf("2027-01-%02d", i+1), "Averylongwordwithnospacesinitwhatsoever"+strings.Repeat("x", 80)))
	}
	return es
}

func screenWith(w, h int, es ...entry) *screen {
	s := newScreen(w, h)
	s.update(snap(es...))
	return s
}

// press types text, where <name> is a named key, one key every two seconds.
func press(s *screen, text string) (last action) {
	for len(text) > 0 {
		if text[0] == '<' {
			name, rest, _ := strings.Cut(text[1:], ">")
			s.now = s.now.Add(2 * time.Second)
			last, text = s.key(key{name: name}), rest
			continue
		}
		r := []rune(text)[0]
		s.now = s.now.Add(2 * time.Second)
		last, text = s.key(key{name: "rune", r: r}), text[len(string(r)):]
	}
	return last
}

func shown(s *screen) string {
	var ls []string
	for _, l := range s.render() {
		ls = append(ls, l.text)
	}
	return strings.Join(ls, "\n")
}

func shows(t *testing.T, s *screen, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(shown(s), w) {
			t.Fatalf("the screen does not show %q:\n%s", w, shown(s))
		}
	}
}

func TestNothingIsDrawnOutsideThePane(t *testing.T) {
	long := strings.Repeat("yes, and 日本語 too; ", 30)
	for _, size := range [][2]int{{60, 12}, {30, 5}, {20, 4}, {200, 50}, {10, 2}, {1, 1}} {
		for name, keys := range map[string]string{
			"list": "", "end of list": "G", "line": "2314 " + long, "detail": "<enter>", "detail end": "<enter>G",
			"answer": "a" + long, "answered": "2314 " + long + "<enter>", "find": "/" + long, "snooze": "sxx<enter>",
		} {
			s := screenWith(size[0], size[1], twelve()...)
			press(s, keys)
			for _, msg := range []string{"", strings.Repeat("something went wrong ", 20)} {
				s.say(msg, true)
				ls := s.render()
				if len(ls) > size[1] {
					t.Errorf("%s at %v: %d lines", name, size, len(ls))
				}
				for _, l := range ls {
					if width(l.text) > size[0] || strings.ContainsAny(l.text, "\n\r") {
						t.Errorf("%s at %v: too wide or broken: %q", name, size, l.text)
					}
				}
			}
		}
	}
}

func TestTheListShowsEachAskOnOneLineAndCountsTheHidden(t *testing.T) {
	s := screenWith(60, 12, twelve()...)
	ls := strings.Split(shown(s), "\n")
	if len(ls) != 12 || !strings.HasPrefix(ls[0], "NEEDS YOU  12 open, 1 overdue") || !strings.HasPrefix(ls[1], ">late  2314 harbor: Postgres or SQLite") ||
		!strings.HasPrefix(ls[2], " today 7    a-project-with-a-long-name: ") || !strings.HasPrefix(ls[3], " 01-01 20   orchard: ") || !strings.HasPrefix(ls[11], "+2 more ↑0 ↓2 ") {
		t.Fatalf("60x12:\n%s", shown(s))
	}
	s = screenWith(30, 5, twelve()...)
	shows(t, s, "12 open, 1 overdue", ">late  2314 harbor", "+9 more ↑0 ↓9")
	press(s, "G")
	shows(t, s, ">01-10 29 ", "+9 more ↑9 ↓0")
	press(s, "<up><up><up>k")
	shows(t, s, ">01-06 25 ", "+9 more ↑7 ↓2")
	s = screenWith(60, 12)
	shows(t, s, "Nothing is waiting on you.")
}

func TestAQuestionOpensWholeAndScrolls(t *testing.T) {
	for _, size := range [][2]int{{60, 12}, {30, 5}} {
		e := ent(5, "harbor", "", "First words. "+strings.Repeat("middle ", 60)+"last words")
		s := screenWith(size[0], size[1], e)
		press(s, "<enter>")
		shows(t, s, "1/1 harbor A-5", "First words.")
		all := shown(s)
		for range 100 {
			press(s, "<down>")
			all += "\n" + shown(s)
		}
		if !strings.Contains(strings.Join(strings.Fields(all), " "), "last words") || !strings.Contains(all, "Why: the release waits") {
			t.Fatalf("%v: scrolling does not reach the end:\n%s", size, all)
		}
		press(s, "<esc>")
		shows(t, s, "1 open, 0 overdue")
	}
}

func TestAnAnswerFromTheListTakesOneEnterAndCanBeUndone(t *testing.T) {
	for _, typed := range []string{"2314 yes, both", "A-2314 yes, both", "A-2314: yes, both", "ayes, both"} {
		s := screenWith(60, 12, twelve()...)
		if a := press(s, typed+"<enter>"); a.do != "" || s.mode != inList {
			t.Fatalf("%q: saved at once, or not back in the list: %+v", typed, a)
		}
		shows(t, s, "A-2314 Postgres or SQLite", "yes, both", "u undoes", "11 open")
		s.now = s.now.Add(undoFor)
		if a := s.next(); a != (action{do: "answer", id: "A-2314", text: "yes, both"}) {
			t.Fatalf("%q: got %+v", typed, a)
		}
		s = screenWith(60, 12, twelve()...)
		press(s, typed+"<enter>u")
		s.now = s.now.Add(time.Hour)
		if a := s.next(); a.do != "" || len(s.items) != 12 {
			t.Fatalf("%q was not undone: %+v", typed, a)
		}
	}
}

// The list is reordered, and the ask itself moved or dropped, between every
// two keys of an answer. It still goes to the ask it was typed for.
func TestARefreshNeverMovesAnAnswerToAnotherAsk(t *testing.T) {
	es := twelve()
	orders := [][]entry{slices.Clone(es), es[6:], append([]entry{ent(99, "new", "2026-12-01", "Something more urgent?")}, es...)}
	slices.Reverse(orders[0])
	for i, order := range orders {
		for _, typed := range []string{"j|a|y|es", "7| yes", "j|<enter>|a|yes"} {
			s := screenWith(60, 12, es...)
			for step := range strings.SplitSeq(typed, "|") {
				press(s, step)
				if i != 1 || s.target.id == "A-7" { // orders[1] drops A-7: once it is chosen, it stays chosen
					s.update(snap(order...))
				}
			}
			press(s, "<enter>")
			s.now = s.now.Add(undoFor)
			a := s.next()
			if a.id != "A-7" || a.text != "yes" {
				t.Fatalf("order %d, %s: the answer went to %+v", i, typed, a)
			}
		}
	}
}

func TestTheSelectionFollowsItsAskAcrossARefresh(t *testing.T) {
	es := twelve()
	s := screenWith(60, 12, es...)
	press(s, "jj")
	s.update(snap(append([]entry{ent(99, "new", "2026-12-01", "More urgent?")}, es...)...))
	shows(t, s, ">01-01 20 ")
}

func TestAnIdThatIsNotOpenIsRefused(t *testing.T) {
	s := screenWith(60, 12, twelve()...)
	press(s, "4000 yes<enter>")
	shows(t, s, "A-4000 is not an open ask")
	if a := press(s, "<enter>"); a.do != "" || len(s.unsent) > 0 {
		t.Fatalf("it went on to %+v", a)
	}
}

func TestATooSmallPaneSavesNothing(t *testing.T) {
	s := screenWith(60, 12, twelve()...)
	press(s, "ayes")
	s.w, s.h = 60, 2
	if press(s, "<enter>"); len(s.unsent) != 0 {
		t.Fatalf("took an answer the pane could not show: %+v", s.unsent)
	}
}

func TestAPastedNewlineNeitherConfirmsNorSaves(t *testing.T) {
	s := screenWith(60, 12, twelve()...)
	var d decoder
	for _, k := range d.feed([]byte("\x1b[200~2314 yes\r\n\r\nq\x1b[201~")) {
		if a := s.key(k); a.do != "" {
			t.Fatalf("a paste did %+v", a)
		}
	}
	if s.mode != inLine || string(s.input) != "2314 yes    q" {
		t.Fatalf("mode %d, input %q", s.mode, string(s.input))
	}
}

func TestKeysSplitAcrossReadsAreStillOneKey(t *testing.T) {
	var d decoder
	got := append(d.feed([]byte("\x1b")), d.feed([]byte("[A\xc3"))...)
	got = append(got, d.feed([]byte("\xa9\x1b"))...)
	got = append(got, d.flush()...)
	if want := []key{{name: "up"}, {name: "rune", r: 'é'}, {name: "esc"}}; !slices.Equal(got, want) {
		t.Fatalf("got %+v", got)
	}
}

func TestAFailedReadKeepsTheListAndSaysSo(t *testing.T) {
	s := screenWith(60, 12, twelve()...)
	s.readErr = "no answer from tafereel"
	shows(t, s, "NOT UPDATED since 14:02", "2314 harbor", "the last read failed: no answer from tafereel")
	n := snap(twelve()...)
	n.stale, n.at = "remote unreachable", n.at.Add(time.Hour)
	s.update(n)
	shows(t, s, "NOT UPDATED since 14:02", "remote unreachable")
	s.update(snap(twelve()...))
	shows(t, s, "NEEDS YOU")
}

func TestAFailedAnswerIsShownAndItsWordsComeBack(t *testing.T) {
	s := screenWith(60, 12, twelve()...)
	later := func() action {
		s.now = s.now.Add(undoFor)
		return s.next()
	}
	press(s, "ayes, but in March<enter>")
	a := later()
	s.saved(a, "", errors.New("refused by policy"))
	shows(t, s, "A-2314 NOT saved: refused by policy", ">late  2314")
	press(s, "a")
	shows(t, s, "> yes, but in March█")
	s = screenWith(60, 12, twelve()...)
	press(s, "ayes<enter>")
	a = later()
	s.saved(a, "ok A-2314 answered: yes\n"+onAnswerFailed+"exit status 1\n", nil)
	shows(t, s, "A-2314 answered: yes · the answer is saved", "failed: exit status 1", "11 open")
	s.saved(action{do: "answer", id: "A-7", text: "yes"}, "spooled: tafereel is unreachable\n", nil)
	shows(t, s, "answer queued: yes")
}

func TestSnoozeInTheWatchTakesADate(t *testing.T) {
	s := screenWith(60, 12, twelve()...)
	press(s, "ssoon<enter>")
	shows(t, s, "Snooze A-2314 until", `"soon" is not a date`)
	press(s, "<ctrl-u>3w<enter>")
	s.now = s.now.Add(undoFor)
	if a := s.next(); a != (action{do: "snooze", id: "A-2314", text: "2027-01-13"}) {
		t.Fatalf("got %+v", a)
	}
}

func TestEscapesAndControlCharactersAreStripped(t *testing.T) {
	for in, want := range map[string]string{
		"a\x1b[31mred\x1b[0m b":                    "ared b",
		"\x1b]0;title\x07x\x1b]8;;http://e\x1b\\y": "xy",
		"\x1b]52;c;aGk=\x07z":                      "z",
		"unended \x1b]0;still here":                "unended 0;still here",
		"\u009b2Jx\u009dtitle\u009cy":              "xy",
		"\x1bcreset\x1b(B\x1b7":                    "reset",
		"bell\x07 back\x08 del\x7f nul\x00":        "bell back del nul",
		"\x1b\x1b[2J[2J":                           "[2J",
		"over\rwrite\ttab":                         "over write tab",
		"\u202egnp.exe\u200b":                      "gnp.exe",
		"two\r\nlines":                             "two\nlines",
	} {
		if got := clean(in); got != want {
			t.Errorf("clean(%q) = %q, want %q", in, got, want)
		}
	}
	if got := clean("raw \x9b31m byte"); strings.ContainsRune(got, 0x9b) || strings.Contains(got, "\x9b") {
		t.Errorf("a raw 8-bit CSI byte got through: %q", got)
	}
}

func TestWrapKeepsEveryWordAndTheWidth(t *testing.T) {
	in := "one two  three\n\n日本語日本語 abcdefghijklmnop end"
	ls := wrap(in, 7)
	for _, l := range ls {
		if width(l) > 7 {
			t.Errorf("%q is wider than 7", l)
		}
	}
	squash := func(s string) string { return strings.Join(strings.Fields(s), "") }
	if squash(strings.Join(ls, "")) != squash(in) {
		t.Errorf("wrap lost text: %q", ls)
	}
}

func TestWithNoTerminalTheWatchPrintsTheListOnce(t *testing.T) {
	f := newFixture(t)
	if out := f.must("proj1", "watch"); !strings.Contains(out, "Nothing is waiting on you.") {
		t.Fatalf("empty: %s", out)
	}
	late := idOf(t, f.must("proj1", "add", "Ship \x1b[31mit\x1b[0m?", "--why", "the release waits", "--due", "2026-11-20"))
	soon := idOf(t, f.must("proj2", "add", "Which region?", "--why", "the move waits", "--due", "2026-12-01"))
	off := idOf(t, f.must("proj2", "add", "Rename the module?", "--why", "the tag waits"))
	f.must("proj2", "snooze", off, "3w")
	out := f.must("proj1", "watch")
	ls := strings.Split(strings.TrimSpace(out), "\n")
	if len(ls) != 3 || !strings.Contains(ls[0], "2 open, 1 overdue, 1 snoozed") || ls[1] != "late  "+late+" proj1 Ship it?" || ls[2] != "today "+soon+" proj2 Which region?" {
		t.Fatalf("watch printed %q", out)
	}
	run(t, f.clone, nil, "git", "remote", "set-url", "origin", f.dir+"/gone.git")
	if out := f.must("proj1", "watch"); !strings.Contains(out, "NOT UPDATED") || !strings.Contains(out, late) {
		t.Fatalf("with the remote down: %s", out)
	}
}

func TestANumberedDashNeverAnswersAnotherAsk(t *testing.T) {
	s := screenWith(60, 12, twelve()...)
	press(s, "ja-2314 day<enter>")
	if len(s.unsent) != 0 {
		t.Fatalf("answered: %+v", s.unsent)
	}
	shows(t, s, "to answer A-2314, esc and type 2314 day")
}

func TestACorrectionOfAQueuedAnswerIsSentAsAChange(t *testing.T) {
	es := three()
	s := screenWith(61, 14, es...)
	s.saved(action{do: "answer", id: "A-1", text: "yes"}, "spooled: tafereel is unreachable\n", nil)
	s.target, s.back = es[0], inList
	s.send("answer", "no, stop")
	s.update(snap(es[1:]...)) // the first was replayed and closed the ask
	s.update(snap(es[1:]...))
	s.now = s.now.Add(undoFor)
	if a := s.next(); a != (action{do: "change", id: "A-1", text: "no, stop"}) {
		t.Fatalf("got %+v", a)
	}
}
