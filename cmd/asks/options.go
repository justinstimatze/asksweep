package main

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"
)

// option is one answer the asker offers: a label and what happens if it is
// chosen. effect is "" only for the choices made up for an ask filed with none.
type option struct {
	Label  string `json:"label"`
	Effect string `json:"effect"`
}

const (
	maxHeadline = 60
	maxLabel    = 40
)

// emptyLabels decide nothing. The person can always answer in their own words.
var emptyLabels = map[string]bool{"other": true, "something else": true, "none of these": true, "maybe": true, "it depends": true,
	"depends": true, "not sure": true, "unsure": true, "tbd": true, "later": true, "you decide": true, "up to you": true}

// choices checks what add was given to choose from and returns the item
// sections that hold it, one option a line as "label: what happens", the
// recommended one first. Binaries older than these sections pass over them
// and show the question, why and default as before.
func choices(headline string, opts []string, recommend, undo, def string) (map[string]string, error) {
	headline, recommend, undo = cleanLine(headline), cleanLine(recommend), cleanLine(undo)
	if n := len([]rune(headline)); n > maxHeadline {
		return nil, fmt.Errorf("refused: --headline is %d characters, and a list row holds %d; name the decision and leave the rest to the question", n, maxHeadline)
	}
	secs := map[string]string{"headline": headline, "recommend": recommend, "undo": undo}
	if len(opts) == 0 {
		if recommend != "" {
			return nil, errors.New("refused: --recommend is about the first --option, and there is none")
		}
		return secs, nil
	}
	switch {
	case len(opts) == 1 || len(opts) > 4:
		return nil, fmt.Errorf("refused: %d --option; give 2 to 4", len(opts))
	case headline == "":
		return nil, errors.New(`refused: options need --headline, the decision in a few words ("Job queue on the small box")`)
	case recommend == "" || strings.EqualFold(strings.Trim(recommend, ":. "), "none"):
		return nil, errors.New(`refused: options need --recommend "<why the first option>", or --recommend "none: <what nobody knows yet>"`)
	case undo == "":
		return nil, errors.New(`refused: options need --undo "<how a choice is undone, and what that costs>", or --undo cannot`)
	}
	var parsed []option
	for _, o := range opts {
		label, effect, _ := strings.Cut(cleanLine(o), ": ")
		label, effect = strings.TrimSpace(label), strings.TrimSpace(effect)
		same := func(p option) bool { return strings.EqualFold(p.Label, label) || strings.EqualFold(p.Effect, effect) }
		switch {
		case effect == "" || strings.EqualFold(label, effect):
			return nil, fmt.Errorf(`refused: --option %q does not say what happens if it is chosen; write "SQLite: one file to back up; one writer at a time"`, o)
		case len([]rune(label)) > maxLabel:
			return nil, fmt.Errorf("refused: the option label %q is over %d characters; put the rest after the colon", label, maxLabel)
		case emptyLabels[strings.Trim(strings.ToLower(label), ".! ")]:
			return nil, fmt.Errorf("refused: the option %q decides nothing; own words are always offered", label)
		case slices.ContainsFunc(parsed, same):
			return nil, fmt.Errorf("refused: the option %q repeats another one's label or consequence", label)
		}
		parsed = append(parsed, option{label, effect})
	}
	if def != "" && !slices.ContainsFunc(parsed, func(o option) bool { return strings.EqualFold(o.Label, strings.TrimSpace(def)) }) {
		return nil, errors.New("refused: --default must be the label of one of the options")
	}
	var b strings.Builder
	for _, o := range parsed {
		b.WriteString(o.Label + ": " + o.Effect + "\n")
	}
	secs["options"] = strings.TrimSpace(b.String())
	return secs, nil
}

// cannotUndo is whether --undo says there is no way back.
func cannotUndo(undo string) bool {
	return regexp.MustCompile(`(?i)^(cannot|can't|can not|never|impossible|irreversible)\b`).MatchString(strings.TrimSpace(undo))
}

func (t task) options() []option {
	var out []option
	for _, l := range strings.Split(t.sec("options"), "\n") {
		if label, effect, ok := strings.Cut(cleanLine(l), ": "); ok {
			out = append(out, option{label, effect})
		}
	}
	return out
}

var (
	// askRe is the opening a headline taken from the question does without.
	askRe     = regexp.MustCompile(`(?i)^(?:\[[^\]]*\]\s*)*(?:(?:shall|may|can|should|do) (?:i|we)\s+)?`)
	sentence  = regexp.MustCompile(`[.?!](?:\s|$)`)
	notYesNo  = regexp.MustCompile(`(?i)^(?:when|if)\b|\b(?:or|which|who|whom|whose|what|where|why|how|unless|instead|alternative)\b|:`)
	tellsHow  = regexp.MustCompile(`(?i)\b(?:say|reply|answer with|answer here|tell me|type|pick|choose|only you can)\b`)
	asksForIt = regexp.MustCompile(`(?i)^(?:can|could|would|will) you\b`)
)

// headlineOf is the ask's headline, or its first sentence when it was filed
// without one.
func headlineOf(headline, text string) string {
	if headline != "" {
		return headline
	}
	if i := sentence.FindStringIndex(text); i != nil {
		text = text[:i[0]+1]
	}
	r := []rune(text[len(askRe.FindString(text)):])
	if len(r) == 0 {
		return text
	}
	return strings.ToUpper(string(r[:1])) + string(r[1:])
}

// yesNo is whether text is plainly a question that yes or no answers whole:
// one question mark, in a sentence with no word that asks for more than that,
// and nothing telling the person what to write or do. A miss costs typing
// "yes"; a wrong hit would save an answer that does not answer.
func yesNo(text string) bool {
	text = strings.TrimSpace(regexp.MustCompile(`^(?:\[[^\]]*\]\s*)+`).ReplaceAllString(text, ""))
	q, _, asks := strings.Cut(text, "?")
	if !asks || strings.Count(text, "?") != 1 {
		return false
	}
	if before := sentence.FindAllStringIndex(q, -1); before != nil {
		q = q[before[len(before)-1][1]:]
	}
	return !notYesNo.MatchString(q) && !asksForIt.MatchString(q) && !tellsHow.MatchString(text)
}

// offered is what the person can choose by number: the options filed, or for
// an ask filed with none, yes and no when they answer it, and its default.
func offered(opts []option, text, def string) []option {
	if len(opts) > 0 {
		return opts
	}
	if yesNo(text) {
		// 1 always means yes and 2 no, so a default such as "yes, only the
		// staging one" takes that place.
		opts = []option{{Label: "Yes"}, {Label: "No"}}
		switch first, _, _ := strings.Cut(strings.ToLower(def), ","); strings.TrimRight(first, ". ") {
		case "yes":
			opts[0].Label = def
			return opts
		case "no":
			opts[1].Label = def
			return opts
		}
	}
	if def != "" {
		opts = append(opts, option{Label: def})
	}
	return opts
}

// inTurn puts asks in the order they are gone through: late ones and those
// due today first; in each of those two parts, project by project, starting
// with the most urgent; and in a project, after each ask the one that shares
// the most rare words with it, so what was just read still helps. An ask
// that names another by its id shares a very rare word with it. list comes
// sorted by urgency, and that decides what words do not.
func inTurn(list []entry, today string) []entry {
	bag := make(map[string][]string, len(list))
	df := map[string]int{}
	for _, e := range list {
		// The colon keeps an id whole and apart from other numbers.
		ws := append(words(e.text), e.id)
		for _, id := range regexp.MustCompile(`\bA-[0-9]+\b`).FindAllString(e.text+" "+e.why, -1) {
			if !slices.Contains(ws, id) {
				ws = append(ws, id)
			}
		}
		bag[e.id] = ws
		for _, w := range ws {
			df[w]++
		}
	}
	near := func(a, b entry) (n float64) {
		for _, w := range bag[a.id] {
			if slices.Contains(bag[b.id], w) {
				n += math.Log(float64(len(list)+1) / float64(df[w]))
			}
		}
		return n
	}
	pressing := func(e entry) bool { return e.due != "" && e.due <= today }
	left, out := slices.Clone(list), make([]entry, 0, len(list))
	for len(left) > 0 {
		best, score := 0, -1.0
		if len(out) > 0 {
			last := out[len(out)-1]
			for i, e := range left {
				if e.project == last.project && pressing(e) == pressing(last) {
					if n := near(last, e); n > score {
						best, score = i, n
					}
				}
			}
		}
		if score < 0 { // a new project, or the end of what is pressing
			if i := slices.IndexFunc(left, pressing); i >= 0 {
				best = i
			}
		}
		out = append(out, left[best])
		left = slices.Delete(left, best, best+1)
	}
	return out
}

// clarifyLabel marks an ask that waits on the one who asked it: the person
// wants to know more before deciding.
const clarifyLabel = "needs-context"

func (t task) needsContext() bool { return slices.Contains(t.Lists["labels"], clarifyLabel) }

// clarify records what the person needs to know before deciding. The ask
// stays open, and keeps its default from being applied, until asks reply.
func (w *ws) clarify(id, text string) (string, error) {
	t, err := w.find(id)
	if err != nil {
		return "", err
	}
	if !w.waiting(t) {
		return "", fmt.Errorf("%s is not an ask waiting on %s", shortID(t.ID), w.c.person)
	}
	// The label goes first: a comment without it would leave the ask looking
	// decidable, and its default would still be applied.
	if !t.needsContext() {
		if err := w.write("fields", "asks", "-task", t.ID, "-add", "labels="+clarifyLabel); err != nil {
			return "", err
		}
	}
	if err := w.write("comment", "asks", "-task", t.ID, "-text", w.c.person+" asks: "+text); err != nil {
		return "", err
	}
	return fmt.Sprintf("ok %s waits on its asker: %s\n", shortID(t.ID), text) + w.tell(w.c.onClarify, onClarifyFailed, t, func(it *item) { it.Clarify = text }), nil
}

// reply gives the person the context they asked for and brings the ask back.
func (w *ws) reply(id, text string) (string, error) {
	t, err := w.find(id)
	if err != nil {
		return "", err
	}
	if !w.waiting(t) {
		return "", fmt.Errorf("%s is not an ask waiting on %s", shortID(t.ID), w.c.person)
	}
	if err := w.write("comment", "asks", "-task", t.ID, "-text", "reply: "+text); err != nil {
		return "", err
	}
	if t.needsContext() {
		if err := w.write("fields", "asks", "-task", t.ID, "-remove", "labels="+clarifyLabel); err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("ok %s is back with %s\n", shortID(t.ID), w.c.person), nil
}

// clarifying is what the person last asked about t, "" when it does not wait
// on its asker.
func (w *ws) clarifying(t task) string {
	if !t.needsContext() {
		return ""
	}
	for _, c := range slices.Backward(t.Comments) {
		if q, ok := strings.CutPrefix(c.Text, w.c.person+" asks: "); ok {
			return q
		}
	}
	return "more context"
}

// day is a comment's or an item's date.
func day(at int64) string { return time.Unix(at, 0).Format(time.DateOnly) }
