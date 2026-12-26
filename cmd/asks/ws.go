package main

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	chk "github.com/justinstimatze/asksweep/internal/checks"
)

// errDown: the workspace's remote could not be reached, so nothing was
// written and the write may be spooled.
type errDown struct{ msg string }

func (e errDown) Error() string { return "tafereel unreachable: " + e.msg }

type ws struct {
	c cfg
	// ctx bounds the tafereel calls; nil means no bound.
	ctx context.Context
	// was is the answer that change is replacing.
	was string
}

type section struct {
	Name string `json:"name"`
	Text string `json:"text"`
	At   int64  `json:"at"`
}

type question struct {
	N      int    `json:"n"`
	To     string `json:"to"`
	Text   string `json:"text"`
	At     int64  `json:"at"`
	Answer *struct {
		Text string `json:"text"`
	} `json:"answer"`
}

type task struct {
	ID        string              `json:"id"`
	Status    string              `json:"status"`
	Objective string              `json:"objective"`
	FiledBy   string              `json:"filed_by"`
	LastAt    int64               `json:"last_at"`
	Title     string              `json:"title"`
	Questions []question          `json:"questions"`
	Sections  []section           `json:"sections"`
	Fields    map[string]string   `json:"fields"`
	Lists     map[string][]string `json:"lists"`
	Comments  []comment           `json:"comments"`
	Closed    *comment            `json:"closed"`
}

// due is tafereel's due field.
func (t task) due() string { return t.Fields["due"] }

// blocks is the task in another workspace the ask blocks, WORKSPACE:ID,
// kept as a label; "" when it names none.
func (t task) blocks() string {
	for _, l := range t.Lists["labels"] {
		if b, ok := strings.CutPrefix(l, "blocks:"); ok {
			return b
		}
	}
	return ""
}

// defaulted is whether the sweep answered the ask with its default.
func (t task) defaulted() bool { return slices.Contains(t.Lists["labels"], "defaulted") }

// held is whether the ask must stay the person's: its default is only a
// recommendation, and the sweep never applies it.
func (t task) held() bool { return slices.Contains(t.Lists["labels"], "hold") }

// overdueHeld is a held ask past its due date, which stays open and is shown first.
func (w *ws) overdueHeld(t task) bool {
	return t.held() && !w.snoozed(t) && t.due() != "" && t.due() < w.c.today.Format(time.DateOnly)
}

// allWorktrees is the worktree label of an item every worktree is shown.
const allWorktrees = "all"

// worktree is the label worktree:<name>, set on items filed from a
// repository with more than one worktree.
func (t task) worktree() string {
	for _, l := range t.Lists["labels"] {
		if p, ok := strings.CutPrefix(l, "worktree:"); ok {
			return p
		}
	}
	return ""
}

func (t task) open() bool { return t.Status != "closed" && t.Status != "done" }

func (t task) sec(name string) string {
	for _, s := range t.Sections {
		if s.Name == name {
			return s.Text
		}
	}
	return ""
}

// filedAt is when the item was first raised: its oldest section, or the
// earlier date an item imported from an older list keeps in since.
func (t task) filedAt() int64 {
	at := t.LastAt
	for _, s := range t.Sections {
		at = min(at, s.At)
	}
	if d, err := time.ParseInLocation(time.DateOnly, t.sec("since"), time.Local); err == nil {
		at = min(at, d.Unix())
	}
	return at
}

// openQuestion is the ask's unanswered question to the person, if any.
func (t task) openQuestion(person string) *question {
	for i := range t.Questions {
		if q := &t.Questions[i]; q.To == person && q.Answer == nil {
			return q
		}
	}
	return nil
}

// lastAnswer is the text of the ask's latest answered question, or "".
func (t task) lastAnswer() string {
	for _, q := range slices.Backward(t.Questions) {
		if q.Answer != nil {
			return q.Answer.Text
		}
	}
	return ""
}

// apart runs tafereel in a session of its own, so the hangup a closing
// terminal sends to everything on it can't stop a write halfway.
var apart bool

// tf runs one tafereel verb on the workspace as agent. "asks" stands for this
// machine's writer, ASKS_AGENT: two machines writing as one identity fork its
// lane, so each machine after the first has its own.
func (w *ws) tf(verb, agent string, args ...string) ([]byte, error) {
	if agent == "asks" {
		agent = w.c.agent
	}
	argv := append([]string{verb, "-repo", w.c.clone, "-roots", filepath.Join(w.c.keys, "roots"),
		"-as", agent + "@" + w.c.person, "-key", filepath.Join(w.c.keys, agent+".key")}, args...)
	cmd := exec.Command(w.c.tafereel, argv...)
	if w.ctx != nil {
		// Bounded: kill the call when the context ends, and stop waiting
		// on pipes its children may still hold.
		cmd = exec.CommandContext(w.ctx, w.c.tafereel, argv...)
		cmd.WaitDelay = 100 * time.Millisecond
	}
	if apart {
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	}
	// A session's TAFEREEL_* settings (its clone, agent or token) are for
	// its own workspace; asks names its own on the command line.
	cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "TAFEREEL_") })
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err == nil {
		return out, nil
	}
	var res struct {
		Errors []string `json:"errors"`
	}
	if json.Unmarshal(out, &res) == nil && len(res.Errors) > 0 {
		return out, errors.New(strings.Join(res.Errors, "; "))
	}
	return out, fmt.Errorf("tafereel %s: %v: %s", verb, err, strings.TrimSpace(stderr.String()+" "+string(out)))
}

// write runs a write verb after checking that the remote is reachable
// (git ls-remote).
func (w *ws) write(verb, agent string, args ...string) error {
	if err := w.reachable(); err != nil {
		return err
	}
	// Another writer moving the same ref between tafereel's read and its
	// push is a race, not a refusal: wait a little and try the same write.
	var err error
	for try := 0; try < 10; try++ {
		if _, err = w.tf(verb, agent, append(args, "-json")...); err == nil || !strings.Contains(err.Error(), "moved since read") {
			return err
		}
		time.Sleep(time.Duration(50+rand.IntN(200<<min(try, 3))) * time.Millisecond)
	}
	return err
}

func (w *ws) export() ([]task, map[string]bool, error) { return w.readExport() }

// exportLocal reads the clone as it stands, never fetching: for the hook.
func (w *ws) exportLocal() ([]task, error) {
	t, _, err := w.readExport("-local")
	return t, err
}

// exportLocalCached is exportLocal for the session-start hook, which runs on
// every session in every project. A local export makes tafereel start about
// two git processes per stream (some 200 on a year-old store), which costs
// seconds when the machine is short of memory. The export only changes when
// a ref of the clone does, so it is kept on disk keyed by the clone's refs
// and the roots it is verified against, and reused until either moves.
func (w *ws) exportLocalCached() ([]task, error) {
	key, ok := w.exportKey()
	if !ok {
		return w.exportLocal()
	}
	path := filepath.Join(w.c.state, "export-local.jsonl")
	if b, err := os.ReadFile(path); err == nil {
		if head, body, found := bytes.Cut(b, []byte("\n")); found && string(head) == key {
			return parseExport(body), nil
		}
	}
	out, err := w.tf("export", "asks", "-local")
	if err != nil {
		return nil, err
	}
	if os.MkdirAll(w.c.state, 0o700) == nil {
		// A temp file of its own: two hooks can miss the cache at once.
		if tmp, err := os.CreateTemp(w.c.state, "export-local-*.tmp"); err == nil {
			_, werr := tmp.Write(append([]byte(key+"\n"), out...))
			if cerr := tmp.Close(); werr == nil && cerr == nil {
				_ = os.Rename(tmp.Name(), path)
			}
			_ = os.Remove(tmp.Name())
		}
	}
	return parseExport(out), nil
}

// exportKey names the state a local export reflects: every ref of the clone
// and the modification time of each root key. ok is false when git cannot
// list the refs, and the caller then exports without the cache.
func (w *ws) exportKey() (string, bool) {
	out, err := exec.Command("git", "-C", w.c.clone, "for-each-ref", "--format=%(objectname) %(refname)").Output()
	if err != nil {
		return "", false
	}
	h := sha256.New()
	h.Write(out)
	roots := filepath.Join(w.c.keys, "roots")
	if ents, err := os.ReadDir(roots); err == nil {
		for _, e := range ents {
			if fi, err := e.Info(); err == nil {
				fmt.Fprintf(h, "%s %d\n", e.Name(), fi.ModTime().UnixNano())
			}
		}
	} else if fi, err := os.Stat(roots); err == nil {
		fmt.Fprintf(h, "%d\n", fi.ModTime().UnixNano())
	}
	return hex.EncodeToString(h.Sum(nil)), true
}

func (w *ws) readExport(flags ...string) ([]task, map[string]bool, error) {
	out, err := w.tf("export", "asks", flags...)
	if err != nil {
		return nil, nil, err
	}
	return parseExportAll(out)
}

func parseExport(out []byte) []task {
	t, _, _ := parseExportAll(out)
	return t
}

func parseExportAll(out []byte) ([]task, map[string]bool, error) {
	var tasks []task
	objs := map[string]bool{}
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		var line struct {
			Task      *task `json:"task"`
			Objective *struct {
				ID string `json:"id"`
			} `json:"objective"`
		}
		if json.Unmarshal(sc.Bytes(), &line) != nil {
			continue
		}
		if line.Task != nil && idRe.MatchString(line.Task.ID) {
			tasks = append(tasks, *line.Task)
		}
		if line.Objective != nil {
			objs[line.Objective.ID] = true
		}
	}
	return tasks, objs, sc.Err()
}

var idRe = regexp.MustCompile(`^[al]-[0-9]+$`)

func projectOf(t task) string { return cmp.Or(t.sec("project"), t.Objective) }

// file files one item under the next free number, trying higher numbers
// when another writer reserved the same one first.
//
// tafereel lets a retry by the same filer pass its reservation
// (kernel.ReserveTask), so two asks@ processes racing for one number would
// both get it and their filings would merge. Numbering therefore holds a
// host-wide lock. The highest number comes from the task heads on the
// remote, which a reservation pushes at once; lane events are published in
// the background, so another clone's newest filing may not be readable yet.
func (w *ws) file(proj, kind string, sections, fields map[string]string, extra ...string) (task string, err error) {
	unlock, err := w.lock("file.lock")
	if err != nil {
		return "", err
	}
	defer unlock()
	n, err := w.highest()
	if err != nil {
		return "", err
	}
	_, objs, err := w.export()
	if err != nil {
		return "", err
	}
	obj := proj
	if !objs[proj] {
		obj = "unsorted"
	}
	args := []string{"-objective", obj}
	for _, k := range slices.Sorted(func(yield func(string) bool) {
		for k := range sections {
			if !yield(k) {
				return
			}
		}
	}) {
		if sections[k] != "" {
			args = append(args, "-section", k+"="+sections[k])
		}
	}
	args = append(args, extra...)
	for try := 1; try <= 30; try++ {
		id := fmt.Sprintf("%s-%d", kind, n+try)
		err = w.write("file", "asks", append([]string{"-task", id}, args...)...)
		if err == nil {
			return id, w.setFields(id, fields)
		}
		if !strings.Contains(err.Error(), "already filed") {
			return "", err
		}
	}
	return "", fmt.Errorf("no free %s- number after 30 tries: %w", kind, err)
}

// setFields writes tafereel's own fields: due (a deadline nothing closes on)
// and the worktree label, which export -labels can filter on.
func (w *ws) setFields(id string, fields map[string]string) error {
	var args []string
	if d := fields["due"]; d != "" {
		args = append(args, "-set", "due="+d)
	}
	if p := fields["worktree"]; p != "" {
		args = append(args, "-add", "labels=worktree:"+p)
	}
	if fields["hold"] != "" {
		args = append(args, "-add", "labels=hold")
	}
	if b := fields["blocks"]; b != "" {
		args = append(args, "-add", "labels=blocks:"+b)
	}
	if len(args) == 0 {
		return nil
	}
	if err := w.write("fields", "asks", append([]string{"-task", id}, args...)...); err != nil {
		return fmt.Errorf("filed %s but its fields were not set: %w", shortID(id), err)
	}
	return nil
}

func (w *ws) add(proj, worktree, q, why, check, due, def, blocks string, hold bool, choose map[string]string) (string, error) {
	held := ""
	if hold {
		held = "1"
	}
	// Show what was already answered before filing, so a question asked
	// before is read, not asked again. A failed read never blocks the add.
	prior := ""
	if tasks, _, err := w.export(); err == nil {
		if found := w.priorAnswers(tasks, proj, q, 3); found != "" {
			prior = "asked before? closed asks that match:\n" + found +
				"if one answers this, drop the new ask with asks drop <id> \"answered in <A-n>\"\n"
		}
	}
	secs := map[string]string{"spec": q, "why": why, "check": check, "default": def, "project": proj}
	maps.Copy(secs, choose)
	id, err := w.file(proj, "a", secs,
		map[string]string{"due": due, "worktree": worktree, "hold": held, "blocks": blocks})
	if err != nil {
		return prior, err // printed even when the add is spooled
	}
	if err := w.write("ask", "asks", "-task", id, "-to", w.c.person, "-text", q); err != nil {
		return prior, fmt.Errorf("filed %s but the question was not asked: %w", shortID(id), err)
	}
	return prior + fmt.Sprintf("ok %s (%s), asked %s\n", shortID(id), proj, w.c.person), nil
}

func (w *ws) deferWork(proj, worktree, work, when, check string, days int) (string, error) {
	secs := map[string]string{"spec": work, "when": when, "check": check, "project": proj}
	var extra []string
	if days > 0 {
		secs["days"] = strconv.Itoa(days)
		extra = []string{"-expires", strconv.Itoa(days) + "d"}
	}
	id, err := w.file(proj, "l", secs, map[string]string{"worktree": worktree}, extra...)
	if err != nil {
		return "", err
	}
	out := "ok " + shortID(id)
	if days > 0 {
		out += ", expires " + w.c.today.AddDate(0, 0, days).Format(time.DateOnly) + " unless touched"
	}
	if check != "" {
		out += ", closes when " + check + " passes"
	}
	return out + "\n", nil
}

// find reads the workspace and returns the open item id.
func (w *ws) find(id string) (task, error) {
	id, err := taskID(id)
	if err != nil {
		return task{}, err
	}
	tasks, _, err := w.export()
	if err != nil {
		return task{}, err
	}
	for _, t := range tasks {
		if t.ID == id {
			if !t.open() {
				return t, fmt.Errorf("%s is already %s", shortID(id), t.Status)
			}
			return t, nil
		}
	}
	return task{}, fmt.Errorf("no item %s", shortID(id))
}

func (w *ws) origin() string {
	if out, err := exec.Command("git", "rev-parse", "--show-toplevel").Output(); err == nil {
		return strings.TrimSpace(string(out))
	}
	d, _ := os.Getwd()
	return d
}

func (w *ws) closeItem(proj, id, how, text string) (string, error) {
	t, err := w.find(id)
	if err != nil {
		return "", err
	}
	if p := projectOf(t); p != proj {
		return "", fmt.Errorf("refused: %s belongs to %s, not %s; pass --project %s if you mean it", shortID(t.ID), p, proj, p)
	}
	outcome, verb := "done-elsewhere", "done"
	if how == "drop" {
		outcome, verb = "wontdo", "dropped"
	}
	reason := fmt.Sprintf("closed-from:%s (%s) %s", proj, w.origin(), verb)
	if text != "" {
		reason += ": " + text
	}
	if err := w.write("close", "asks", "-task", t.ID, "-outcome", outcome, "-text", reason); err != nil {
		return "", err
	}
	return fmt.Sprintf("ok %s %s\n", shortID(t.ID), verb), nil
}

// answer records the person's words on an open ask and closes it. An ask
// can be open with no open question: its add stopped before the question
// was asked, or an earlier answer was saved and its close failed. Then the
// question is asked first, unless these same words are already its answer.
func (w *ws) answer(id, text string) (string, error) {
	t, err := w.find(id)
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(t.ID, "a-") {
		return "", fmt.Errorf("%s is a loose end, not an ask; close it with asks done %s", shortID(t.ID), shortID(t.ID))
	}
	q := t.openQuestion(w.c.person)
	if q == nil && t.lastAnswer() != text {
		if err := w.write("ask", "asks", "-task", t.ID, "-to", w.c.person, "-text", t.sec("spec")); err != nil {
			return "", err
		}
		if t, err = w.find(id); err != nil {
			return "", err
		}
		if q = t.openQuestion(w.c.person); q == nil {
			return "", fmt.Errorf("%s has no open question for %s", shortID(t.ID), w.c.person)
		}
	}
	if q != nil {
		if err := w.write("answer", "asks", "-task", t.ID, "-answers", fmt.Sprintf("Q%d", q.N), "-text", text); err != nil {
			return "", err
		}
	}
	reason := fmt.Sprintf("closed-from:%s (%s) answered by %s, recorded by %s@%s: %s", projectOf(t), w.origin(), w.c.person, w.c.agent, w.c.person, text)
	if err := w.write("close", "asks", "-task", t.ID, "-outcome", "done-elsewhere", "-text", reason); err != nil {
		return "", fmt.Errorf("answered %s but did not close it: %w", shortID(t.ID), err)
	}
	return fmt.Sprintf("ok %s answered: %s\n", shortID(t.ID), text) +
		w.relay(t, fmt.Sprintf("Answered %s, the ask this task waits on (%s): %s", shortID(t.ID), oneLine(t.sec("spec")), text)) +
		w.onAnswer(t, text), nil
}

// change replaces the person's answer to an ask that it closed. The ask is
// reopened and answered again, so both answers stay in its history.
func (w *ws) change(id, text string) (string, error) {
	t, err := w.find(id)
	if err == nil {
		return w.answer(id, text)
	}
	if t.ID == "" || !strings.HasPrefix(t.ID, "a-") {
		return "", err
	}
	was := t.lastAnswer()
	if was == "" {
		return "", fmt.Errorf("%s was closed with no answer: %w", shortID(t.ID), err)
	}
	if was == text {
		return fmt.Sprintf("ok %s keeps its answer: %s\n", shortID(t.ID), text), nil
	}
	if err := w.write("reopen", "asks", "-task", t.ID, "-text", fmt.Sprintf("%s changed the answer", w.c.person)); err != nil {
		return "", err
	}
	w.was = was
	return w.answer(id, text)
}

// linkTask records the task an open ask blocks, once: an ask already
// linked keeps its link.
func (w *ws) linkTask(id, ref string) (string, error) {
	t, err := w.find(id)
	if err != nil {
		return "", err
	}
	if !t.open() {
		return "", fmt.Errorf("%s is closed", shortID(t.ID))
	}
	if cur := t.blocks(); cur != "" {
		return "", fmt.Errorf("%s is already linked to %s", shortID(t.ID), cur)
	}
	if err := w.write("fields", "asks", "-task", t.ID, "-add", "labels=blocks:"+ref); err != nil {
		return "", err
	}
	return fmt.Sprintf("ok %s linked to %s\n", shortID(t.ID), ref), nil
}

// relay posts what settled ask t on the task in another workspace it
// blocks, so that task's agents see the answer where they work: tafereel
// passes over a task given back for a person's answer until someone else
// writes to it. It says where the answer went, or why it did not.
func (w *ws) relay(t task, text string) string {
	ref := t.blocks()
	if ref == "" {
		return ""
	}
	name, id, _ := strings.Cut(ref, ":")
	l, err := w.c.link(name)
	if err == nil {
		err = l.comment(w.c.tafereel, id, text)
	}
	if err != nil {
		return fmt.Sprintf("not posted to %s: %v; post the answer there by hand\n", ref, err)
	}
	return fmt.Sprintf("posted to %s\n", ref)
}

// applyDefault answers an ask past its due date with the default it was filed
// with, the way answer does, and marks it (label) so list --defaulted
// can show what was taken.
func (w *ws) applyDefault(t task) error {
	def := strings.TrimSpace(t.sec("default"))
	q := t.openQuestion(w.c.person)
	if q == nil {
		return fmt.Errorf("%s has no open question for %s", shortID(t.ID), w.c.person)
	}
	if err := w.write("fields", "sweep", "-task", t.ID, "-add", "labels=defaulted"); err != nil {
		return err
	}
	if err := w.write("answer", "sweep", "-task", t.ID, "-answers", fmt.Sprintf("Q%d", q.N), "-text", def); err != nil {
		return err
	}
	reason := fmt.Sprintf("closed-from:%s (sweep) applied by default on %s, no answer by the due date %s: %s", projectOf(t), w.c.today.Format(time.DateOnly), t.due(), def)
	return w.write("close", "sweep", "-task", t.ID, "-outcome", "done-elsewhere", "-text", reason)
}

func (w *ws) list(proj, worktree string, mine, all, defaulted, snoozed, full, asJSON bool) (string, error) {
	tasks, _, err := w.export()
	if err != nil {
		return "", err
	}
	var keep []task
	putOff := 0
	for _, t := range tasks {
		switch {
		case defaulted:
			if t.defaulted() && (all || mine || projectOf(t) == proj) && (worktree == "" || t.worktree() == worktree) {
				keep = append(keep, t)
			}
		case !t.open():
		case mine && !w.waiting(t):
		case !mine && !all && projectOf(t) != proj:
		case worktree != "" && t.worktree() != worktree:
		case snoozed && !w.snoozed(t):
		case mine && !snoozed && w.snoozed(t):
			putOff++
		default:
			keep = append(keep, t)
		}
	}
	w.byUrgency(keep)
	if asJSON {
		items := make([]item, 0, len(keep))
		for _, t := range keep {
			items = append(items, w.item(t))
		}
		return encode(items)
	}
	var b strings.Builder
	for i, t := range keep {
		if full {
			if i > 0 {
				b.WriteString("\n---\n\n")
			}
			b.WriteString(w.text(t))
			continue
		}
		where := projectOf(t)
		if p := t.worktree(); p != "" {
			where += "/" + p
		}
		fmt.Fprintf(&b, "%s · %s · %dd", shortID(t.ID), where, int(w.c.today.Sub(time.Unix(t.filedAt(), 0)).Hours()/24))
		b.WriteString(w.dueNote(t))
		if d, _ := strconv.Atoi(t.sec("days")); d > 0 {
			b.WriteString(" · expires " + time.Unix(t.LastAt, 0).AddDate(0, 0, d).Format(time.DateOnly))
		}
		if c := t.sec("check"); c != "" {
			b.WriteString(" · check " + c)
		}
		if t.defaulted() {
			b.WriteString(" · DEFAULTED " + oneLine(t.sec("default")))
		}
		b.WriteString(" · " + oneLine(t.sec("spec")))
		if wh := t.sec("when"); wh != "" {
			b.WriteString(" (when: " + oneLine(wh) + ")")
		}
		b.WriteString("\n")
	}
	if b.Len() == 0 {
		b.WriteString("nothing open\n")
	}
	if putOff > 0 {
		fmt.Fprintf(&b, "snoozed: %d more · asks list --mine --snoozed\n", putOff)
	}
	return b.String(), nil
}

// waiting is whether t is an open ask of the person's. One with no open
// question counts: a write that stopped halfway left it, and only an answer
// settles it.
func (w *ws) waiting(t task) bool {
	if !t.open() || t.ID[0] != 'a' {
		return false
	}
	n := len(t.Questions)
	return t.openQuestion(w.c.person) != nil || n == 0 || t.Questions[n-1].Answer != nil && t.Questions[n-1].To == w.c.person
}

// byUrgency sorts a real deadline first, then the oldest; a held ask past
// its due date leads.
func (w *ws) byUrgency(tasks []task) {
	slices.SortStableFunc(tasks, func(a, b task) int {
		da, db := cmp.Or(a.due(), "9999"), cmp.Or(b.due(), "9999")
		return cmp.Or(heldFirst(w.overdueHeld(a), w.overdueHeld(b)), cmp.Compare(da, db), cmp.Compare(a.filedAt(), b.filedAt()), cmp.Compare(a.ID, b.ID))
	})
}

func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 120 {
		return string(r[:119]) + "…"
	}
	return s
}

// sweep closes, as sweep@<person>, every open item whose check passed, then
// lets tafereel expire the ones whose TTL ran out.
func (w *ws) sweep(local bool) (string, error) {
	tasks, _, err := w.export()
	if err != nil {
		return "", err
	}
	var b strings.Builder
	closed, errs := 0, 0
	byCheck := map[string]bool{}
	for _, t := range tasks {
		spec := t.sec("check")
		if !t.open() || spec == "" {
			continue
		}
		k, arg, err := chk.Parse(spec)
		if err != nil || (local && k.Network) {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		res, detail := k.Run(ctx, arg)
		cancel()
		switch res {
		case chk.Settled:
			reason := fmt.Sprintf("closed-from:%s (sweep) closed by check %s", projectOf(t), spec)
			if err := w.write("close", "sweep", "-task", t.ID, "-outcome", "done-elsewhere", "-text", reason); err != nil {
				return b.String(), err
			}
			closed++
			byCheck[t.ID] = true
			fmt.Fprintf(&b, "closed %s by check %s\n", shortID(t.ID), spec)
		case chk.Errored:
			errs++
			fmt.Fprintf(&b, "check error on %s (%s): %s\n", shortID(t.ID), spec, detail)
		}
	}
	// The checks can take minutes. Read again, so an ask answered or snoozed
	// meanwhile is not given its default.
	if tasks, _, err = w.export(); err != nil {
		return b.String(), err
	}
	// An ask past its due date takes the default it was filed with. Asks with
	// no default stay open. A snoozed ask keeps the whole of the day it comes
	// back, so the person sees it before its default applies. An ask the person
	// wants to know more about is not taken by default either.
	defaulted := 0
	today := w.c.today.Format(time.DateOnly)
	for _, t := range tasks {
		// Nor is one with an answer: a change of it stopped halfway.
		if !t.open() || byCheck[t.ID] || t.lastAnswer() != "" || t.held() || t.needsContext() || t.ID[0] != 'a' || strings.TrimSpace(t.sec("default")) == "" || t.due() == "" || t.due() >= today || t.snoozeDate() >= today {
			continue
		}
		if err := w.applyDefault(t); err != nil {
			errs++
			fmt.Fprintf(&b, "default error on %s: %v\n", shortID(t.ID), err)
			continue
		}
		defaulted++
		fmt.Fprintf(&b, "defaulted %s: %s\n", shortID(t.ID), oneLine(t.sec("default")))
		b.WriteString(w.relay(t, fmt.Sprintf("%s, the ask this task waits on (%s), passed its due date %s with no answer, so its default applies: %s (posted by the asks sweep)", shortID(t.ID), oneLine(t.sec("spec")), t.due(), t.sec("default"))))
	}
	out, err := w.tf("expire", "sweep")
	if err != nil {
		return b.String(), err
	}
	// tafereel writes through git plumbing, which never triggers git's
	// automatic gc, so the clone collects loose objects and refs without
	// bound: 38,882 loose objects and 2,304 loose refs on a year-old store,
	// each read opening thousands of files. The sweep is the routine job, so
	// it keeps the clone packed. Best-effort: a failure here is not a sweep
	// failure.
	_ = exec.Command("git", "-C", w.c.clone, "gc", "--auto", "--quiet").Run()
	expired := strings.Fields(string(out))
	for _, id := range expired {
		fmt.Fprintf(&b, "expired %s\n", shortID(id))
	}
	_ = os.MkdirAll(w.c.state, 0o700)
	_ = os.WriteFile(filepath.Join(w.c.state, "last-sweep"), []byte(time.Now().Format(time.RFC3339)), 0o600)
	fmt.Fprintf(&b, "sweep: %d closed by check, %d answered by default, %d expired, %d errors\n", closed, defaulted, len(expired), errs)
	return b.String(), nil
}

// lock takes an exclusive flock on a file in the state directory.
func (w *ws) lock(name string) (func(), error) {
	if err := os.MkdirAll(w.c.state, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(w.c.state, name), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
}

var headRe = regexp.MustCompile(`refs/tafereel/head/[al]-([0-9]+)$`)

// highest is the largest a-/l- number reserved here or on the remote.
func (w *ws) highest() (int, error) {
	remote, err := exec.Command("git", "-C", w.c.clone, "ls-remote", "origin", "refs/tafereel/head/*").CombinedOutput()
	if err != nil {
		return 0, errDown{msg: firstLine(string(remote))}
	}
	local, _ := exec.Command("git", "-C", w.c.clone, "for-each-ref", "--format=%(refname)", "refs/tafereel/head/").Output()
	n := 0
	for _, l := range strings.Split(string(remote)+"\n"+string(local), "\n") {
		if m := headRe.FindStringSubmatch(strings.TrimSpace(l)); m != nil {
			v, _ := strconv.Atoi(m[1])
			n = max(n, v)
		}
	}
	return n, nil
}

// dueNote is " · due D", or " · PAST DUE D" once the date has gone by: a flag
// for re-raising the item, never a reason to close it.
func (w *ws) dueNote(t task) string {
	d := t.due()
	if w.snoozed(t) {
		return " · snoozed until " + t.snoozeDate()
	}
	if q := w.clarifying(t); q != "" {
		return " · WAITS ON ITS ASKER: " + oneLine(q)
	}
	if d == "" {
		return ""
	}
	if d < w.c.today.Format(time.DateOnly) {
		if t.held() {
			return " · OVERDUE (held for " + w.c.person + ") " + d
		}
		return " · PAST DUE " + d
	}
	return " · due " + d
}

// heldFirst sorts an overdue held ask ahead of everything else.
func heldFirst(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return -1
	}
	return 1
}
