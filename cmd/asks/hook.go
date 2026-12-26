package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// hookCwd is the directory the session starts in. Run by hand, the hook gets
// no input, so it waits a second at most and then uses the current directory.
func hookCwd(stdin io.Reader) string {
	got := make(chan string, 1)
	go func() {
		var in struct {
			Cwd string `json:"cwd"`
		}
		_ = json.NewDecoder(stdin).Decode(&in)
		got <- in.Cwd
	}()
	select {
	case cwd := <-got:
		return cwd
	case <-time.After(time.Second):
		return ""
	}
}

// hook is the SessionStart view. It reads the local clone only (the cron
// sweep keeps it current), prints nothing when there is nothing to say, and
// never fails a session: every error makes it silent.
//
// It prints the project's open asks and up to three loose ends, then one line
// for the person when their count changed since it last printed, or the
// oldest ask is over a week old, or the sweep has gone stale.
func (w *ws) hook(stdin io.Reader) string {
	if cwd := hookCwd(stdin); cwd != "" {
		_ = os.Chdir(cwd)
	}
	tasks, err := w.exportLocalCached()
	if err != nil {
		return ""
	}
	var b strings.Builder
	if proj, err := w.c.projectHere(); err == nil && w.c.validProject(proj) == nil {
		b.WriteString(w.projectBlock(proj, w.c.worktreeHere(), tasks))
	}
	b.WriteString(w.personLine(tasks))
	return b.String()
}

// projectBlock lists this worktree's items before the rest of the project's:
// an ask filed for every worktree (--worktree all) can block any of them.
func (w *ws) projectBlock(proj, worktree string, tasks []task) string {
	var asks, loose []task
	snoozed := 0
	for _, t := range tasks {
		if !t.open() || projectOf(t) != proj {
			continue
		}
		if w.snoozed(t) {
			snoozed++
		} else if t.ID[0] == 'a' {
			asks = append(asks, t)
		} else {
			loose = append(loose, t)
		}
	}
	told := w.answeredLately(proj, worktree, tasks)
	if len(asks)+len(loose) == 0 {
		return told
	}
	mine := func(t task) bool { return worktree == "" || t.worktree() == worktree }
	pastDue := func(t task) bool { return t.due() != "" && t.due() < w.c.today.Format(time.DateOnly) }
	first := func(a, b task, f func(task) bool) int {
		switch {
		case f(a) == f(b):
			return 0
		case f(a):
			return -1
		}
		return 1
	}
	// This worktree's asks, past due first, then the oldest: at most 8. Asks
	// for every worktree: at most 3. Other worktrees' asks only when past due,
	// at most 3. A project with many worktrees can hold
	// many asks, and a session should not open on all of them.
	everyone := func(t task) bool { return t.worktree() == allWorktrees && worktree != allWorktrees }
	slices.SortFunc(asks, func(a, b task) int {
		return cmp.Or(first(a, b, task.needsContext), first(a, b, w.overdueHeld), first(a, b, mine), first(a, b, everyone), first(a, b, pastDue), cmp.Compare(a.filedAt(), b.filedAt()))
	})
	slices.SortFunc(loose, func(a, b task) int { return cmp.Or(first(a, b, mine), cmp.Compare(w.expiry(a), w.expiry(b))) })
	var shown []task
	nMine, nAll, nOther := 0, 0, 0
	for _, t := range asks {
		switch {
		case w.overdueHeld(t), t.needsContext(): // held for the person, or waiting on this project: always shown
		case mine(t) && nMine < 8:
			nMine++
		case everyone(t) && nAll < 3:
			nAll++
		case !mine(t) && pastDue(t) && nOther < 3:
			nOther++
		default:
			continue
		}
		shown = append(shown, t)
	}
	var b strings.Builder
	b.WriteString(told)
	fmt.Fprintf(&b, "asks for %s: %d open for %s, %d loose ends\n", proj, len(asks), w.c.person, len(loose))
	for _, t := range shown {
		fmt.Fprintf(&b, "%s%s · %dd%s · %s\n", shortID(t.ID), worktreeTag(t), w.ageDays(t), w.dueNote(t), clip(oneLine(t.sec("spec")), 200))
		if t.needsContext() {
			fmt.Fprintf(&b, "  %s can't decide %s without this; answer it with asks reply %s \"<text>\"\n", w.c.person, shortID(t.ID), shortID(t.ID))
		}
	}
	if snoozed > 0 {
		fmt.Fprintf(&b, "snoozed by %s: %d more asks, not to be raised again before their date · asks list --snoozed\n", w.c.person, snoozed)
	}
	if n := len(asks) - len(shown); n > 0 {
		more := "asks list"
		if worktree != "" {
			more = "asks list --worktree " + worktree + " · all: asks list"
		}
		fmt.Fprintf(&b, "omitted: %d more asks · %s\n", n, more)
	}
	for i, t := range loose {
		if i == 3 {
			fmt.Fprintf(&b, "omitted: %d more loose ends · asks list\n", len(loose)-3)
			break
		}
		line := shortID(t.ID) + worktreeTag(t)
		if e := w.expiry(t); e < 1<<62 {
			line += " · expires " + time.Unix(e, 0).Format(time.DateOnly)
		}
		if c := t.sec("check"); c != "" {
			line += " · check " + c
		}
		fmt.Fprintf(&b, "%s · %s (when: %s)\n", line, oneLine(t.sec("spec")), oneLine(t.sec("when")))
	}
	b.WriteString("answered: asks answer <id> \"<words>\" · close: asks done <L-id> · drop: asks drop <id> \"<why>\" · new: asks add / asks defer (asks -h)\n")
	return b.String()
}

// answeredFor is how long an answer is shown to new sessions.
const answeredFor = 48 * time.Hour

// answeredLately is the newest answers, at most 5, to the asks filed here:
// the session that asked may have ended before they came.
func (w *ws) answeredLately(proj, worktree string, tasks []task) string {
	var got []task
	for _, t := range tasks {
		if t.ID[0] == 'a' && !t.open() && projectOf(t) == proj && t.lastAnswer() != "" && t.Closed != nil &&
			time.Since(time.Unix(t.Closed.At, 0)) < answeredFor &&
			(worktree == "" || t.worktree() == worktree || t.worktree() == allWorktrees) {
			got = append(got, t)
		}
	}
	if len(got) == 0 {
		return ""
	}
	slices.SortFunc(got, func(a, b task) int { return cmp.Compare(b.Closed.At, a.Closed.At) })
	var b strings.Builder
	fmt.Fprintf(&b, "settled in the last two days, by %s unless it says otherwise (act on any not carried out yet):\n", w.c.person)
	for i, t := range got {
		if i == 5 {
			fmt.Fprintf(&b, "omitted: %d more\n", len(got)-5)
			break
		}
		fmt.Fprintf(&b, "%s · %s → %s\n", shortID(t.ID), clip(headlineOf(t.sec("headline"), oneLine(t.sec("spec"))), 90), clip(oneLine(strings.TrimPrefix(w.settled(t), "answer: ")), 160))
	}
	return b.String()
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

func worktreeTag(t task) string {
	if p := t.worktree(); p != "" {
		return " [" + p + "]"
	}
	return ""
}

func (w *ws) expiry(t task) int64 {
	if d, _ := strconv.Atoi(t.sec("days")); d > 0 {
		return time.Unix(t.LastAt, 0).AddDate(0, 0, d).Unix()
	}
	return 1 << 62
}

func (w *ws) ageDays(t task) int {
	return int(w.c.today.Sub(time.Unix(t.filedAt(), 0)).Hours() / 24)
}

func (w *ws) personLine(tasks []task) string {
	n, oldest := 0, 0
	for _, t := range tasks {
		if w.waiting(t) && !w.snoozed(t) && !t.needsContext() {
			n++
			oldest = max(oldest, w.ageDays(t))
		}
	}
	sweep, fix := "never swept", " (run asks sweep from cron)"
	stale := true
	if fi, err := os.Stat(filepath.Join(w.c.state, "last-sweep")); err == nil {
		ago := time.Since(fi.ModTime())
		sweep = "sweep " + ago.Round(time.Minute).String() + " ago"
		stale, fix = ago > 3*time.Hour, " (STALE: check the cron line for asks sweep)"
	}
	seenPath := filepath.Join(w.c.state, "person-seen")
	key := strconv.Itoa(n)
	prev, _ := os.ReadFile(seenPath)
	if n == 0 && !stale || string(prev) == key && oldest <= 7 && !stale {
		return ""
	}
	_ = os.MkdirAll(w.c.state, 0o700)
	_ = os.WriteFile(seenPath, []byte(key), 0o600)
	if stale {
		sweep = strings.ToUpper(sweep) + fix
	}
	if n == 0 {
		return "asks: nothing for " + w.c.person + ", " + sweep + "\n"
	}
	return fmt.Sprintf("asks: %d for %s, oldest %dd, %s · asks list --mine\n", n, w.c.person, oldest, sweep)
}
