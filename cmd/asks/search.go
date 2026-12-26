package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// A match is one item that shares enough of a query's words to be worth
// reading before the question is asked again.
type match struct {
	t     task
	score float64 // share of the query's weight the item holds, 0..1
	words []string
}

var wordRe = regexp.MustCompile(`[\p{L}\p{N}]+`)

var stopWords = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`the and for are but not you your yours with this that these those from into onto
		what which who whom whose when where why how was were has have had does did done can could should would will
		shall may might must its it's our ours they them their there here then than just also only any all each
		some such about over under after before again more most other same very too yes now out off one two own
		let lets get got make made use used being been doing ask asks asked question answer answered please`) {
		stopWords[w] = true
	}
}

// words is the text's search terms: lower case, letters and digits only,
// three characters or more, common words left out, each once. A number
// counts at any length: it is what tells PR 40 from PR 41.
func words(s string) []string {
	var out []string
	for _, w := range wordRe.FindAllString(strings.ToLower(s), -1) {
		if (isNumber(w) || utf8.RuneCountInString(w) >= 3) && !stopWords[w] && !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	return out
}

func isNumber(w string) bool {
	return strings.IndexFunc(w, func(r rune) bool { return !unicode.IsDigit(r) }) < 0
}

// haystack is every text an item carries: the question or work, why, the
// default, each answer, the close note and every comment.
func haystack(t task) []string {
	parts := []string{t.Title, t.sec("headline"), t.sec("spec"), t.sec("options"), t.sec("why"), t.sec("default"), t.sec("when")}
	for _, q := range t.Questions {
		parts = append(parts, q.Text)
		if q.Answer != nil {
			parts = append(parts, q.Answer.Text)
		}
	}
	if t.Closed != nil {
		parts = append(parts, t.Closed.Text)
	}
	for _, c := range t.Comments {
		parts = append(parts, c.Text)
	}
	return words(strings.Join(parts, " "))
}

// has is whether the item's words hold the query word: the same word, or
// one starting with the other when the shorter is four characters or more,
// so "secret" finds "secrets" and "reviews" finds "review". A number only
// matches itself.
func has(hay []string, q string) bool {
	for _, h := range hay {
		if h == q {
			return true
		}
		if isNumber(h) || isNumber(q) {
			continue
		}
		short, long := h, q
		if len(short) > len(long) {
			short, long = long, short
		}
		if utf8.RuneCountInString(short) >= 4 && strings.HasPrefix(long, short) {
			return true
		}
	}
	return false
}

// search ranks the items against the query. Each query word is weighted by
// how rare it is among the items, so a match on "keyring" counts for more
// than one on "merge". An item matches when it holds at least half the
// query's weight and at least two of its words (all of them for a one-word
// query). Best first, then newest.
func search(tasks []task, query string) []match {
	q := words(query)
	if len(q) == 0 {
		return nil
	}
	hays := make([][]string, len(tasks))
	df := make([]int, len(q))
	for i, t := range tasks {
		hays[i] = haystack(t)
		for j, w := range q {
			if has(hays[i], w) {
				df[j]++
			}
		}
	}
	weight := make([]float64, len(q))
	var total float64
	for j := range q {
		weight[j] = math.Log(float64(len(tasks)+1)/float64(df[j]+1)) + 1
		total += weight[j]
	}
	need := min(2, len(q))
	var out []match
	for i, t := range tasks {
		var got float64
		var hit []string
		for j, w := range q {
			if has(hays[i], w) {
				got += weight[j]
				hit = append(hit, w)
			}
		}
		if len(hit) >= need && got/total >= 0.5 {
			out = append(out, match{t: t, score: got / total, words: hit})
		}
	}
	slices.SortStableFunc(out, func(a, b match) int {
		if a.score != b.score {
			if a.score > b.score {
				return -1
			}
			return 1
		}
		return int(b.t.LastAt - a.t.LastAt)
	})
	return out
}

// settled is what closed the item, in its own words: the person's latest
// answer, else the default the sweep applied, else the close note without
// the closed-from:<project> (<path>) prefix every close carries. The sweep
// stores a default as an answer, so on a defaulted ask an answer with the
// default's text is the default, not the person's word.
func (w *ws) settled(t task) string {
	def := strings.TrimSpace(t.sec("default"))
	took := t.defaulted() && def != ""
	if a := t.lastAnswer(); a != "" && !(took && strings.TrimSpace(a) == def) {
		return "answer: " + a
	}
	if t.Closed == nil {
		return ""
	}
	if took {
		return "default taken, nobody answered: " + def
	}
	note := t.Closed.Text
	if rest, ok := strings.CutPrefix(note, "closed-from:"); ok {
		if _, after, ok := strings.Cut(rest, ") "); ok {
			note = after
		}
	}
	return "closed " + time.Unix(t.Closed.At, 0).Format(time.DateOnly) + " with no answer recorded: " + note
}

// matchText prints one match in three lines: id, where, state and date;
// the question; what settled it, or that it is still open.
func (w *ws) matchText(m match) string {
	t := m.t
	where := projectOf(t)
	if wt := t.worktree(); wt != "" {
		where += "/" + wt
	}
	state := "open since " + time.Unix(t.filedAt(), 0).Format(time.DateOnly)
	if !t.open() && t.Closed != nil {
		state = t.Status + " " + time.Unix(t.Closed.At, 0).Format(time.DateOnly)
	}
	s := fmt.Sprintf("%s · %s · %s · matched %s\n  %s\n", shortID(t.ID), where, state, strings.Join(m.words, " "), oneLine(t.sec("spec")))
	if a := w.settled(t); a != "" {
		s += "  " + a + "\n"
	}
	return s
}

// searchCmd is asks search: every item, open or closed, in every project.
func (w *ws) searchCmd(query string, limit int) (string, error) {
	tasks, _, err := w.export()
	if err != nil {
		return "", err
	}
	ms := search(tasks, query)
	if len(ms) == 0 {
		return "no match\n", nil
	}
	var b strings.Builder
	for i, m := range ms {
		if i == limit {
			fmt.Fprintf(&b, "omitted: %d more\n", len(ms)-limit)
			break
		}
		b.WriteString(w.matchText(m))
	}
	return b.String(), nil
}

// answered is whether a closed ask carries an answer: the person's words,
// or the default the sweep took. An ask dropped or closed with no answer
// settles nothing, so only asks search shows it.
func (t task) answered() bool {
	if t.open() {
		return false
	}
	for _, q := range t.Questions {
		if q.Answer != nil {
			return true
		}
	}
	return t.defaulted() && t.sec("default") != ""
}

// answeredAsks keeps project proj's closed asks that carry an answer: the
// ones to read before asking again. Another project's answers stay out,
// since they can be that project's private business.
func answeredAsks(tasks []task, proj string) []task {
	var out []task
	for _, t := range tasks {
		if strings.HasPrefix(t.ID, "a-") && t.answered() && projectOf(t) == proj {
			out = append(out, t)
		}
	}
	return out
}

// priorAnswers is project proj's answered asks that match q, up to n, as
// printed text; "" when none does.
func (w *ws) priorAnswers(tasks []task, proj, q string, n int) string {
	ms := search(answeredAsks(tasks, proj), q)
	var b strings.Builder
	for i, m := range ms {
		if i == n {
			break
		}
		b.WriteString(w.matchText(m))
	}
	return b.String()
}

// hookAskBudget is how long hook-ask may take in all: its input, its git
// calls, the export and the matching. A cached export reads in
// milliseconds; a miss runs a local export that can take seconds, and the
// question must not wait on it.
const hookAskBudget = 1500 * time.Millisecond

// hookAskGrace is how long past the budget hook-ask waits for a killed
// export to be reaped.
const hookAskGrace = 200 * time.Millisecond

// hookAsk is the PreToolUse hook on AskUserQuestion. For each question it
// prints the answered asks of the session's project that match it, read
// from the local clone, as context for the agent; it never denies, and any
// error, a run over budget, or no match makes it silent.
func (w *ws) hookAsk(stdin io.Reader) string {
	ctx, cancel := context.WithTimeout(context.Background(), hookAskBudget)
	defer cancel()
	w.ctx = ctx
	done := make(chan string, 1)
	go func() { done <- w.hookAskText(stdin) }()
	select {
	case out := <-done:
		return out
	case <-ctx.Done():
	}
	select {
	case <-done:
	case <-time.After(hookAskGrace):
	}
	return ""
}

// hookAskText is hookAsk's work, without its budget.
func (w *ws) hookAskText(stdin io.Reader) (out string) {
	defer func() {
		if recover() != nil {
			out = ""
		}
	}()
	var in struct {
		Cwd       string `json:"cwd"`
		ToolInput struct {
			Questions []struct {
				Question string `json:"question"`
			} `json:"questions"`
		} `json:"tool_input"`
	}
	if json.NewDecoder(stdin).Decode(&in) != nil || len(in.ToolInput.Questions) == 0 {
		return ""
	}
	if in.Cwd != "" {
		_ = os.Chdir(in.Cwd)
	}
	proj, err := w.c.projectHere()
	if err != nil || w.c.validProject(proj) != nil {
		return ""
	}
	tasks, err := w.exportLocalCached()
	if err != nil {
		return ""
	}
	var b strings.Builder
	for _, q := range in.ToolInput.Questions {
		if found := w.priorAnswers(tasks, proj, q.Question, 3); found != "" {
			fmt.Fprintf(&b, "Asked before? %q matches closed asks:\n%s", oneLine(q.Question), found)
		}
	}
	if b.Len() == 0 {
		return ""
	}
	b.WriteString("Read each match above. If one already answers this question, act on that answer and drop the question, or ask only what it leaves open and quote it. If this is a new question, continue.\n")
	js, _ := json.Marshal(map[string]any{"hookSpecificOutput": map[string]any{
		"hookEventName": "PreToolUse", "additionalContext": clean(b.String())}})
	return string(js) + "\n"
}
