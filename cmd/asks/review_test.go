package main

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// three asks with options (the last held), as the watch reads them.
func three() []entry {
	es := []entry{ent(1, "harbor", "2026-12-20", "Postgres or SQLite?"), ent(2, "harbor", "2027-01-02", "Which day do the pumps rest?"), ent(3, "harbor", "2027-01-03", "Delete the old reports?")}
	for i := range es {
		es[i].why, es[i].undo, es[i].headline = "the release", "an hour's work", []string{"Job queue", "Dry day", "Old reports"}[i]
		es[i].opts = []option{{"First", "it costs an hour"}, {"Second", "it costs a day"}}
		es[i].advice = "it is cheaper"
	}
	es[2].hold, es[2].undo = true, "cannot"
	return es
}

func TestANumberAnswersAndOpensTheNextAsk(t *testing.T) {
	s := screenWith(61, 12, three()...)
	press(s, "<enter>")
	shows(t, s, "1/3 harbor A-1 · late 12-20", "Job queue", "Why: the release", "Undo: an hour's work", "1 First (recommended)", "it costs a day", "Recommended: it is cheaper")
	if a := press(s, "2"); a.do != "" {
		t.Fatalf("it was saved at once: %+v", a)
	}
	shows(t, s, "2/3 harbor A-2", "u undoes")
	s.now = s.now.Add(undoFor)
	if a := s.next(); a != (action{do: "answer", id: "A-1", text: "Second: it costs a day"}) {
		t.Fatalf("got %+v", a)
	}
}

func TestUndoStepsBackThroughEveryUnsavedAnswer(t *testing.T) {
	s := screenWith(61, 12, three()...)
	press(s, "<enter>")
	shows(t, s, "Job queue")
	press(s, "1")
	shows(t, s, "Dry day")
	press(s, "afrom <enter>") // own words
	shows(t, s, "3/3")
	press(s, "u")
	shows(t, s, "2/3 harbor A-2", "nothing was saved")
	press(s, "u")
	shows(t, s, "1/3 harbor A-1")
	s.now = s.now.Add(time.Hour)
	if a := s.next(); a.do != "" || len(s.items) != 3 {
		t.Fatalf("after undo, got %+v and %d asks", a, len(s.items))
	}
}

func TestAHeldAskNeedsAChoiceOfItsOwn(t *testing.T) {
	s := screenWith(61, 12, three()[2:]...)
	press(s, "<enter>")
	shown(s)
	press(s, "<enter>")
	if len(s.unsent) != 0 {
		t.Fatal("Enter took a choice nobody moved to")
	}
	shows(t, s, "to a choice first")
	press(s, "<down><down><enter>")
	if len(s.unsent) != 1 || s.unsent[0].text != "Second: it costs a day" || s.unsent[0].at.Sub(s.now) != undoFor {
		t.Fatalf("unsent: %+v", s.unsent)
	}
}

func TestEnterTakesTheMarkedChoice(t *testing.T) {
	s := screenWith(61, 14, three()...)
	marked := func() (out string) {
		for _, l := range s.render() {
			if strings.HasSuffix(l.style, ";7") {
				out += l.text
			}
		}
		return out
	}
	press(s, "<enter>")
	if got := marked(); got != "1 First (recommended)" {
		t.Fatalf("marked %q", got)
	}
	press(s, "j")
	if got := marked(); got != "2 Second" {
		t.Fatalf("marked %q", got)
	}
	press(s, "<enter>")
	shows(t, s, "2/3 harbor A-2")
	press(s, "<enter>")
	if len(s.unsent) != 2 || s.unsent[0].text != "Second: it costs a day" || s.unsent[1].text != "First: it costs an hour" {
		t.Fatalf("%+v", s.unsent)
	}
	es := three()[:1]
	es[0].advice = "none: only you know"
	s = screenWith(61, 14, es...)
	press(s, "<enter>")
	if got := marked(); got != "" {
		t.Fatalf("marked %q with no recommendation", got)
	}
}

func TestAMarkedChoiceIsScrolledIntoView(t *testing.T) {
	es := three()[:1]
	es[0].text = strings.Repeat("a long story ", 60) + "the end."
	s := screenWith(61, 12, es...)
	press(s, "<enter>")
	shown(s)
	press(s, "<down>")
	shows(t, s, "2 Second", "it costs a day")
	press(s, "<enter>")
	if len(s.unsent) != 1 || s.unsent[0].text != "Second: it costs a day" {
		t.Fatalf("%+v", s.unsent)
	}
}

func TestFindNarrowsTheListAndTheReview(t *testing.T) {
	s := screenWith(61, 12, three()...)
	press(s, "/pumps")
	shows(t, s, "Dry day", "/pumps█")
	if len(s.items) != 1 {
		t.Fatalf("%d asks match", len(s.items))
	}
	press(s, "<enter>")
	shows(t, s, "/pumps · esc shows all")
	press(s, "<enter>")
	shows(t, s, "1/1 harbor A-2")
	press(s, "<esc>")
	press(s, "<esc>")
	if len(s.items) != 3 {
		t.Fatalf("Esc left %d asks", len(s.items))
	}
	press(s, "/zzz")
	shows(t, s, "Nothing matches.")
}

// Taps count however fast they come; pasted keys and a key held down do not.
func TestFastKeysCountAndRepeatedOnesDoNot(t *testing.T) {
	s := screenWith(61, 12, three()...)
	press(s, "<enter>")
	shown(s)
	hit := func(after time.Duration, k key) {
		s.now = s.now.Add(after)
		s.key(k)
		shown(s)
	}
	one := key{name: "rune", r: '1'}
	hit(2*time.Second, key{name: "rune", r: '1', pasted: true})
	hit(2*time.Second, key{name: "rune", r: '9'})
	if len(s.unsent) != 0 {
		t.Fatalf("it chose %+v", s.unsent)
	}
	hit(100*time.Millisecond, one)
	hit(100*time.Millisecond, one)
	if len(s.unsent) != 2 || s.target.id != "A-3" {
		t.Fatalf("two quick taps: %+v", s.unsent)
	}
	press(s, "uu")
	shown(s)
	hit(time.Second, one)
	for range 200 {
		hit(33*time.Millisecond, one)
	}
	if len(s.unsent) != 1 || s.target.id != "A-2" {
		t.Fatalf("a held key answered more than one ask: %+v", s.unsent)
	}
}

func TestAChoiceCountsOnlyOnceItsConsequenceWasShown(t *testing.T) {
	es := three()[:1]
	es[0].text = strings.Repeat("a long story ", 60) + "the end."
	s := screenWith(61, 12, es...)
	press(s, "<enter>")
	shows(t, s, "1 First  2 Second", "space: ")
	press(s, "2")
	shows(t, s, "it costs a day", "Enter or 2 again chooses it")
	press(s, "2")
	if len(s.unsent) != 1 {
		t.Fatal("the second press did not count")
	}
}

func TestOwnWordsCanAddToAChoice(t *testing.T) {
	s := screenWith(61, 12, three()...)
	press(s, "<enter>a1 but after Friday<enter>")
	if len(s.unsent) != 1 || s.unsent[0].text != "First, but after Friday" {
		t.Fatalf("%+v", s.unsent)
	}
	press(s, "a2 weeks<enter>")
	if len(s.unsent) != 2 || s.unsent[1].text != "2 weeks" {
		t.Fatalf("%+v", s.unsent)
	}
}

func TestSkipSnoozeAskBackAndTheEndOfTheRun(t *testing.T) {
	s := screenWith(61, 12, three()...)
	press(s, "<enter><right>")
	shows(t, s, "2/3")
	press(s, "<left>")
	shows(t, s, "1/3")
	press(s, "s<enter>mWho reads them?<enter><right>")
	shows(t, s, "End of the list: 0 answered, 1 snoozed, 1 asked back, 1 left", "NEEDS YOU  1 open")
	want := []action{{"snooze", "A-1", "2026-12-24"}, {"clarify", "A-2", "Who reads them?"}}
	for i, u := range s.unsent {
		if u.action != want[i] {
			t.Errorf("got %+v, want %+v", u.action, want[i])
		}
	}
}

func TestARefreshDuringTheReviewMovesNothingAndLosesNothing(t *testing.T) {
	es := three()
	s := screenWith(61, 12, es...)
	press(s, "<enter>")
	shown(s)
	press(s, "1")
	before := shown(s)
	changed := slices.Clone(es)
	changed[1].opts = []option{{"Swapped", "something else"}, {"First", "it costs an hour"}}
	s.update(snap(append([]entry{ent(9, "aaa", "2026-12-01", "More urgent?")}, changed...)...))
	if got := shown(s); strings.Replace(got, "2/4", "2/3", 1) != before {
		t.Fatalf("the screen changed under the reader:\n%s\n%s", before, got)
	}
	if len(s.items) != 3 { // A-1 is answered and must not come back
		t.Fatalf("%d asks", len(s.items))
	}
	s.update(snap(es[1:]...))
	shows(t, s, "A-1 was closed elsewhere, and your answer was not used")
	if len(s.unsent) != 0 {
		t.Fatal("an answer to a closed ask was kept")
	}
}

func TestAFailedSaveInTheReviewSaysSoAndBringsTheAskBack(t *testing.T) {
	s := screenWith(61, 12, three()...)
	press(s, "<enter>")
	shown(s)
	press(s, "1")
	s.now = s.now.Add(undoFor)
	s.saved(s.next(), "", errors.New("refused by policy"))
	shows(t, s, "A-1 NOT saved: refused by policy", "2/3")
	if len(s.items) != 3 {
		t.Fatalf("%d asks", len(s.items))
	}
}

func TestTheReviewFitsEveryPane(t *testing.T) {
	es := three()
	es[1].text, es[1].notes = strings.Repeat("日本語の質問です ", 40), []string{"12-24 pat asks: who?", "12-25 reply: everyone"}
	es[1].hold, es[1].def = true, "Second"
	for _, size := range [][2]int{{20, 4}, {30, 5}, {61, 12}, {100, 30}, {200, 60}} {
		s := screenWith(size[0], size[1], es...)
		check := func(at string) {
			ls := s.render()
			if len(ls) > size[1] {
				t.Errorf("%s at %v: %d lines", at, size, len(ls))
			}
			for _, l := range ls {
				if width(l.text) > size[0] {
					t.Errorf("%s at %v: too wide: %q", at, size, l.text)
				}
			}
		}
		press(s, "<enter>")
		check("first")
		press(s, "<right>")
		for range 60 {
			check("second")
			press(s, " ")
		}
		if size[0] > 60 {
			shows(t, s, "1 First (recommended)", "2 Second (default, never taken by itself)")
		}
		press(s, "2")
		check("chosen")
		press(s, "/a<esc>?")
		check("help")
		press(s, "xm")
		check("ask back")
	}
}

func TestYesAndNoAreOfferedOnlyWhenTheyAnswerTheQuestion(t *testing.T) {
	for text, want := range map[string]bool{
		"Shall I replace the radio key? It was in a backup.":         true,
		"[spend] Order a second ladder? The first one is too short.": true,
		"Paint the shed green? The tin is open.":                     true,
		"Should the import send mail when it fails?":                 true,
		"Postgres or SQLite?":                                        false,
		"Which irrigation plan?":                                     false,
		"May the orchard open to visitors, and on which day?":        false,
		"May I order seeds? Say yes and which catalogue to use.":     false,
		"Could you water the seedlings tonight?":                     false,
		"Put the spare hose in the barn":                             false,
		"Is it live? Is it safe?":                                    false,
		"The box is full. Should I delete the logs?":                 true,
		"If it rains on Sunday, should the pumps stay off?":          false,
	} {
		if got := yesNo(text); got != want {
			t.Errorf("yesNo(%q) = %v", text, got)
		}
	}
	for def, want := range map[string]string{"": "Yes|No", "Yes, only the staging one": "Yes, only the staging one|No", "no": "Yes|no", "Not before May": "Yes|No|Not before May"} {
		var got []string
		for _, o := range offered(nil, "Ship it?", def) {
			got = append(got, o.Label)
		}
		if strings.Join(got, "|") != want {
			t.Errorf("default %q offers %v", def, got)
		}
	}
	if got := offered(nil, "Which plan?", "Plan B"); len(got) != 1 || got[0].Label != "Plan B" {
		t.Errorf("a default alone: %v", got)
	}
}

func TestRelatedAsksFollowEachOtherAndPressingOnesComeFirst(t *testing.T) {
	es := []entry{
		ent(1, "harbor", "2026-12-20", "Late in harbor?"),
		ent(2, "orchard", "2026-12-23", "Due today in orchard?"),
		ent(3, "harbor", "2026-12-28", "Repaint the harbor crane?"),
		ent(4, "orchard", "2026-12-28", "Buy a soil sensor?"),
		ent(5, "harbor", "2026-12-29", "Rename the settings page?"),
		ent(6, "harbor", "2026-12-30", "Close the crane road during the painting of the crane?"),
		ent(7, "harbor", "2026-12-31", "Move the help pages, after A-5?"),
	}
	for i := range es {
		es[i].why = ""
	}
	var got []string
	for _, e := range inTurn(es, "2026-12-23") {
		got = append(got, e.id[2:])
	}
	if strings.Join(got, " ") != "1 2 3 6 5 7 4" {
		t.Fatalf("got %v", got)
	}
}

func TestAddTakesOptionsAndRefusesEmptyOnes(t *testing.T) {
	f := newFixture(t)
	good := []string{"add", "Postgres or SQLite for the queue?", "--why", "the schema", "--headline", "Job queue", "--option", "SQLite: one file; one writer",
		"--option", "Postgres: many writers; one more service", "--recommend", "one box", "--undo", "a day's work"}
	with := func(from, to string) []string {
		a := slices.Clone(good)
		a[slices.Index(a, from)] = to
		return a
	}
	const sqlite, postgres = "SQLite: one file; one writer", "Postgres: many writers; one more service"
	for want, args := range map[string][]string{
		"does not say what happens":   with(sqlite, "SQLite"),
		"decides nothing":             with(postgres, "It depends: on the load"),
		"repeats another":             with(postgres, "Postgres: one file; one writer"),
		"is over 40 characters":       with(postgres, strings.Repeat("long ", 9)+": x"),
		"need --headline":             with("Job queue", ""),
		"need --recommend":            with("one box", "none"),
		"need --undo":                 with("a day's work", ""),
		"--headline is 61 characters": with("Job queue", strings.Repeat("x", 61)),
		"give 2 to 4":                 slices.Concat(good[:8], good[10:]),
		"--default must be the label of one of the options": append(slices.Clone(good), "--default", "MySQL"),
	} {
		f.refused("proj1", want, args...)
	}
	id := idOf(t, f.must("proj1", append(slices.Clone(good), "--default", "sqlite")...))
	out := f.must("proj1", "show", id)
	for _, want := range []string{"headline: Job queue", "option 1: SQLite: one file; one writer", "option 2: Postgres: many", "recommended: one box", "undo: a day's work", "default: sqlite"} {
		if !strings.Contains(out, want) {
			t.Errorf("show lacks %q: %s", want, out)
		}
	}
	id = idOf(t, f.must("proj1", with("a day's work", "cannot")...))
	if out := f.must("proj1", "show", id); !strings.Contains(out, "hold: yes") {
		t.Errorf("--undo cannot did not hold it: %s", out)
	}
	if out := f.must("proj1", "add", "Ship it?", "--why", "x"); !strings.Contains(out, "no options: pat has to type") {
		t.Errorf("no hint: %s", out)
	}
}

func TestAnAskSentBackWaitsForItsAskerAndTakesNoDefault(t *testing.T) {
	f := newFixture(t)
	f.env = append(f.env, "ASKS_ON_CLARIFY=tee "+f.dir+"/told")
	id := idOf(t, f.must("proj1", "add", "Ship it?", "--why", "the release", "--default", "yes", "--due", "2026-11-20"))
	f.must("proj2", "clarify", id, "Who has tried it?")
	if out := f.must("proj1", "sweep", "--local"); strings.Contains(out, "defaulted") {
		t.Fatalf("the default was taken while the asker owes an answer: %s", out)
	}
	if out := f.must("proj1", "watch"); !strings.Contains(out, "0 open, 0 overdue, 1 with the asker") || !strings.Contains(out, "asker "+id) {
		t.Fatalf("watch: %s", out)
	}
	if out := f.must("proj1", "hook"); !strings.Contains(out, "WAITS ON ITS ASKER: Who has tried it?") || !strings.Contains(out, "asks reply "+id) {
		t.Fatalf("hook: %s", out)
	}
	if b := run(t, f.dir, nil, "cat", "told"); !strings.Contains(b, `"needs_context": "Who has tried it?"`) {
		t.Fatalf("ASKS_ON_CLARIFY was given %s", b)
	}
	f.must("proj1", "reply", id, "Two testers, for a week")
	out := f.must("proj1", "watch")
	if !strings.Contains(out, "1 open, 1 overdue") {
		t.Fatalf("after the reply: %s", out)
	}
	if out := f.must("proj1", "show", id); !strings.Contains(out, "pat asks: Who has tried it?") || !strings.Contains(out, "reply: Two testers") {
		t.Fatalf("show: %s", out)
	}
	if out := f.must("proj1", "sweep", "--local"); !strings.Contains(out, "defaulted "+id) {
		t.Fatalf("the default is not taken after the reply: %s", out)
	}
}

func TestAnAnswerCanBeChangedBeforeAndAfterItIsSaved(t *testing.T) {
	es := three()
	s := screenWith(61, 14, es...)
	press(s, "<enter>")
	shown(s)
	press(s, "1") // A-1
	shown(s)
	press(s, "<left>")
	shows(t, s, "Job queue", "not saved yet: First")
	press(s, "2")
	s.now = s.now.Add(undoFor)
	a := s.next()
	if a != (action{do: "answer", id: "A-1", text: "Second: it costs a day"}) {
		t.Fatalf("the change was lost: %+v", a)
	}
	s.saved(a, "ok A-1 answered\n", nil)
	s.update(snap(es[1:]...))
	press(s, "<esc>")
	shows(t, s, "2 open", "done  1 harbor: [Second: it costs a day] Job queue")

	press(s, "G<enter>")
	shows(t, s, "Job queue", "your answer, saved: Second")
	press(s, "s") // a saved answer cannot be put off
	shows(t, s, "is answered and saved")
	press(s, "2") // the same answer again
	if len(s.unsent) != 0 {
		t.Fatalf("the same answer is saved again: %+v", s.unsent)
	}
	press(s, "<esc>G<enter>")
	shown(s)
	press(s, "1")
	press(s, "u") // back to the saved one
	shows(t, s, "your answer stays: Second")
	press(s, "ano, wait")
	shows(t, s, "no, wait")
	press(s, "<enter>")
	s.update(snap(es[1:]...)) // a read while it waits keeps it
	s.now = s.now.Add(undoFor)
	if a = s.next(); a != (action{do: "change", id: "A-1", text: "no, wait"}) {
		t.Fatalf("got %+v", a)
	}
	s.saved(a, "", errors.New("refused"))
	press(s, "<esc><esc>")
	shows(t, s, "[Second: it costs a day]") // what is saved still stands
}

func TestAnAnswerBeingSavedIsShownAndCanBeChanged(t *testing.T) {
	es := three()
	s := screenWith(61, 14, es...)
	press(s, "<enter>")
	shown(s)
	press(s, "1") // A-1
	s.now = s.now.Add(undoFor)
	a := s.next()
	press(s, "<esc>")
	shows(t, s, "done  1 harbor: [First: it costs an hour] Job queue")
	press(s, "G<enter>")
	shows(t, s, "saving your answer: First")
	press(s, "2")
	press(s, "u")
	shows(t, s, "your answer stays: First")
	press(s, "2")
	s.saved(a, "ok A-1 answered\n", nil)
	s.update(snap(es[1:]...))
	s.now = s.now.Add(undoFor)
	if a = s.next(); a != (action{do: "change", id: "A-1", text: "Second: it costs a day"}) {
		t.Fatalf("got %+v", a)
	}
}

func TestChangeReopensTheAskAndTellsBothAnswers(t *testing.T) {
	f := newFixture(t)
	f.onAnswer(`cat > "$1"`)
	id := idOf(t, f.must("proj1", "add", "Ship it?", "--why", "the release waits"))
	f.must("proj1", "answer", id, "yes")
	f.must("proj2", "change", id, "no, in January")
	if out := f.must("proj1", "show", id); !strings.Contains(out, "answer: no, in January") || !strings.Contains(out, "· closed") {
		t.Fatalf("show: %s", out)
	}
	if b := run(t, f.dir, nil, "cat", "heard"); !strings.Contains(b, `"answer": "no, in January"`) || !strings.Contains(b, `"answer_was": "yes"`) {
		t.Fatalf("ASKS_ON_ANSWER was given %s", b)
	}
	dropped := idOf(t, f.must("proj1", "add", "Rename it?", "--why", "the tag"))
	f.must("proj1", "drop", dropped, "moot")
	f.refused("proj1", "closed with no answer", "change", dropped, "yes")
}

func TestEnterAloneAsksWhetherItIsStillNeeded(t *testing.T) {
	s := screenWith(61, 12, three()...)
	press(s, "<enter>m")
	shows(t, s, "is this still needed?")
	press(s, "<enter>")
	if len(s.unsent) != 1 || s.unsent[0].do != "clarify" || s.unsent[0].text != stillNeeded {
		t.Fatalf("got %+v", s.unsent)
	}
}
