package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

type comment struct {
	By   string `json:"by"`
	At   int64  `json:"at"`
	Text string `json:"text"`
}

// item is one ask or loose end whole, as show and list --full print it and
// --json encodes it. Nothing in it is cut.
type item struct {
	ID       string    `json:"id"`
	Status   string    `json:"status"`
	Project  string    `json:"project"`
	Worktree string    `json:"worktree,omitempty"`
	RaisedBy string    `json:"raised_by"`
	RaisedAt string    `json:"raised_at"`
	Text     string    `json:"text"`
	Headline string    `json:"headline,omitempty"`
	Why      string    `json:"why,omitempty"`
	Options  []option  `json:"options,omitempty"`
	Advice   string    `json:"recommend,omitempty"`
	Undo     string    `json:"undo,omitempty"`
	Clarify  string    `json:"needs_context,omitempty"`
	Default  string    `json:"default,omitempty"`
	Due      string    `json:"due,omitempty"`
	PastDue  bool      `json:"past_due,omitempty"`
	Snoozed  string    `json:"snoozed_until,omitempty"`
	Hold     bool      `json:"hold,omitempty"`
	When     string    `json:"when,omitempty"`
	Expires  string    `json:"expires,omitempty"`
	Check    string    `json:"check,omitempty"`
	Task     string    `json:"task,omitempty"`
	Answer   string    `json:"answer,omitempty"`
	Was      string    `json:"answer_was,omitempty"` // to ASKS_ON_ANSWER only: the answer this one replaces
	Closed   *comment  `json:"closed,omitempty"`
	Comments []comment `json:"comments,omitempty"`
}

func (w *ws) item(t task) item {
	it := item{ID: shortID(t.ID), Status: t.Status, Project: projectOf(t), Worktree: t.worktree(),
		RaisedBy: t.FiledBy, // An item imported from an older list keeps its first date in since.
		RaisedAt: cmp.Or(t.sec("since"), time.Unix(t.filedAt(), 0).Format(time.RFC3339)),
		Headline: t.sec("headline"), Options: t.options(), Advice: t.sec("recommend"), Undo: t.sec("undo"),
		Text: t.sec("spec"), Why: t.sec("why"), Default: t.sec("default"), Due: t.due(),
		PastDue: t.open() && t.due() != "" && t.due() < w.c.today.Format(time.DateOnly),
		Hold:    t.held(), When: t.sec("when"), Check: t.sec("check"), Task: t.blocks(), Closed: t.Closed, Comments: t.Comments}
	if d, _ := strconv.Atoi(t.sec("days")); d > 0 && t.open() {
		it.Expires = time.Unix(t.LastAt, 0).AddDate(0, 0, d).Format(time.DateOnly)
	}
	if t.open() && w.snoozed(t) {
		it.Snoozed = t.snoozeDate()
	}
	if t.open() {
		it.Clarify = w.clarifying(t)
	}
	for _, q := range t.Questions {
		if q.To == w.c.person && q.Answer != nil {
			it.Answer = q.Answer.Text
		}
	}
	return it
}

// text prints the header line, the whole question or work, then one labelled
// line for each field that is set.
func (w *ws) text(t task) string {
	it := w.item(t)
	where := it.Project
	if it.Worktree != "" {
		where += "/" + it.Worktree
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s · %s · %s", it.ID, where, it.Status)
	if t.open() {
		b.WriteString(w.dueNote(t))
	}
	fmt.Fprintf(&b, "\n%s\n\n", it.Text)
	field := func(name, v string) {
		if v != "" {
			fmt.Fprintf(&b, "%s: %s\n", name, v)
		}
	}
	field("headline", it.Headline)
	field("why", it.Why)
	for i, o := range it.Options {
		field(fmt.Sprintf("option %d", i+1), o.Label+": "+o.Effect)
	}
	field("option 1 is recommended", it.Advice)
	field("undo", it.Undo)
	if it.Clarify != "" {
		field(w.c.person+" needs to know", it.Clarify+"\nanswer it with: asks reply "+it.ID+` "<text>"`)
	}
	field("default", it.Default)
	field("due", it.Due)
	field("snoozed until", it.Snoozed)
	if it.Hold {
		field("hold", "yes, the default is only a recommendation and is never applied")
	}
	field("when", it.When)
	field("expires", it.Expires)
	field("check", it.Check)
	field("task", it.Task)
	field("raised", it.RaisedAt+" by "+it.RaisedBy)
	field("answer", it.Answer)
	if c := it.Closed; c != nil {
		field("closed "+time.Unix(c.At, 0).Format("2006-01-02 15:04")+" "+c.By, c.Text)
	}
	for _, c := range it.Comments {
		field("comment "+time.Unix(c.At, 0).Format("2006-01-02 15:04")+" "+c.By, c.Text)
	}
	return b.String()
}

// show prints one item whole, open or closed, whichever project it is in.
func (w *ws) show(id string, asJSON bool) (string, error) {
	id, err := taskID(id)
	if err != nil {
		return "", err
	}
	tasks, _, err := w.export()
	if err != nil {
		return "", err
	}
	for _, t := range tasks {
		if t.ID == id {
			if asJSON {
				return encode(w.item(t))
			}
			return w.text(t), nil
		}
	}
	return "", fmt.Errorf("no item %s", shortID(id))
}

func encode(v any) (string, error) {
	var b strings.Builder
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	e.SetIndent("", "  ")
	err := e.Encode(v)
	return b.String(), err
}
