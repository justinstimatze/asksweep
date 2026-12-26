// Command asks files and closes asks (questions only a person can settle) and
// loose ends (deferred agent work) for the project it is run in, in a private
// tafereel workspace. It is a thin wrapper over the tafereel CLI and the wall
// between projects: it closes only the current project's items, and every
// close reason starts with closed-from:<project>.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode"

	chk "github.com/justinstimatze/asksweep/internal/checks"
	ver "github.com/justinstimatze/asksweep/internal/version"
)

// version is stamped by `make install` from the git tag.
var version = "dev"

const usage = `asks: questions for %[1]s and deferred work, one list per project

  asks add "<question>" --why "<what it blocks>"
           --headline "<the decision in a few words>" --option "<label>: <what happens>" (2 to 4, the recommended one first)
           --recommend "<why the first option>" --undo "<how a choice is undone>"
                                       options let %[1]s answer with one key; own words are always offered.
                                       With no good reason to prefer one: --recommend "none: <what nobody knows yet>".
                                       --undo cannot makes the ask a held one
                                       more flags: [--default ANSWER] [--check KIND:ARG] [--due YYYY-MM-DD] [--hold] [--worktree NAME] [--task WS:ID]
                                       ANSWER is taken if none comes by the due date (default due: 7 days out);
                                       an ask without one is never applied and shows PAST DUE until answered
                                       --task: the task in another tafereel workspace (named in the links file)
                                       this ask blocks; its answer, or the default applied, is posted there
                                       --hold: for an ask that must stay %[1]s's (irreversible, spends money, touches
                                       security); the default is only a recommendation, the sweep never applies it,
                                       and once past due it shows as OVERDUE at the top and stays open
  asks defer "<work>" --when "<event>" (--check KIND:ARG | --days 3..30)
  asks done <id> [--note "<text>"]     loose ends only; an ask closes with asks answer (their words) or asks drop
  asks drop <id> "<reason>"
  asks link <id> WS:ID                 name the task an open ask blocks, as --task does at add
  asks answer <id> "<answer>"          from any project; records %[1]s's answer and closes the ask
  asks change <id> "<answer>"          replaces an answer already given; its asker is told both
  asks snooze <id> <date>              put an ask off until 2027-01-15, "jan 15" or 3w: it stays open, leaves list --mine,
                                       and takes no default before then; "off" brings it back; from any project
  asks watch                           a live view of %[1]s's open asks, to go through them one by one and answer;
                                       with no terminal on stdout it prints the list once
  asks clarify <id> "<what you need to know>"
                                       %[1]s's question back to whoever asked: the ask stays open, waits on its asker, and takes no default
  asks reply <id> "<text>"             the asker's answer to that, which brings the ask back to %[1]s
  asks search "<words>" [--limit N]    every item, open or closed, in every project, whose text, answer, close note
                                       or comments hold most of the words; prints each with its answer (default 10)
  asks show <id> [--json]              one item whole, open or closed, from any project: the full question, --why,
                                       default, due date, hold, check, linked task, who raised it and when, comments
  asks list [--mine | --all] [--worktree NAME] [--full | --json]
                                       default: this project's open items; --defaulted: asks closed by their default;
                                       --mine leaves out snoozed asks; --snoozed: only those;
                                       --full: each item whole, as show prints it; --json: the same fields as an array
  asks sweep [--local]                 as sweep@%[1]s: close items whose check passed or that expired,
                                       and answer asks past their due date with their default
  asks inbox --owner LOGIN [--project NAME]
                                       file a held ask for each open issue or pull request on LOGIN's
                                       repositories opened by someone else (not a bot) and not yet answered,
                                       under the project named like the repository, else NAME; each closes
                                       once LOGIN comments there or it closes (check gh-replied)
  asks doctor                          sync the clone with the remote (tafereel sync) and replay the write spool
  asks hook                            SessionStart: this project's open items, read locally; silent on any error
  asks hook-ask                        PreToolUse on AskUserQuestion: this project's answered asks matching each
                                       question, as context; read locally; silent on no match, a slow read or any error
  asks hook-answer                     UserPromptSubmit: open asks this session filed or just named, so an answer
                                       %[1]s types in the chat closes them; silent on none, a slow read or any error

Every command takes --project NAME to act on another project than the git root's.
Check kinds (copy one):
%[2]s`

func main() {
	if len(os.Args) < 2 || os.Args[1] == "-h" || os.Args[1] == "--help" || os.Args[1] == "help" {
		fmt.Printf(usage, config().person, chk.Menu())
		return
	}
	if os.Args[1] == "-version" || os.Args[1] == "--version" || os.Args[1] == "version" {
		fmt.Println(ver.String(version))
		return
	}
	if os.Args[1] == "hook" {
		defer func() { _ = recover() }() // a failure must not greet every session
		fmt.Print(clean((&ws{c: config()}).hook(os.Stdin)))
		return
	}
	if os.Args[1] == "hook-ask" {
		// A hook that exits non-zero blocks the question, so a panic,
		// in config too, ends silent and exit 0.
		defer func() { _ = recover() }()
		fmt.Print((&ws{c: config()}).hookAsk(os.Stdin))
		return
	}
	if os.Args[1] == "hook-answer" {
		defer func() { _ = recover() }() // a failure must not block the prompt
		fmt.Print(clean((&ws{c: config()}).hookAnswer(os.Stdin)))
		return
	}
	out, err := dispatch(config(), os.Args[1], os.Args[2:], true)
	out = printable(out)
	if out != "" {
		fmt.Print(out)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "asks: "+err.Error())
		os.Exit(1)
	}
}

// dispatch runs one command. spool says whether a write that fails because
// tafereel is unreachable may go to the spool (false while replaying it).
func dispatch(c cfg, cmd string, args []string, spool bool) (out string, err error) {
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(new(strings.Builder))
	why := fs.String("why", "", "add: what the answer unblocks")
	check := fs.String("check", "", "add, defer: KIND:ARG that settles it")
	due := fs.String("due", "", "add: when the default is taken, YYYY-MM-DD (default: 7 days from today)")
	def := fs.String("default", "", "add: the answer taken if none comes by the due date; without one the ask waits for an answer")
	headline := fs.String("headline", "", "add: the decision in a few words")
	var opts []string
	fs.Func("option", `add: one choice, "label: what happens if it is chosen"; 2 to 4, the recommended one first`, func(v string) error { opts = append(opts, v); return nil })
	recommend := fs.String("recommend", "", `add: why the first option is the one to take, or "none: what nobody knows yet"`)
	undo := fs.String("undo", "", `add: how a choice is undone and what that costs, or "cannot"`)
	when := fs.String("when", "", "defer: the event that makes the work doable")
	days := fs.Int("days", 0, "defer: close as expired after this many days, 3..30")
	note := fs.String("note", "", "done: what settled it")
	project := fs.String("project", "", "act on this project")
	worktree := fs.String("worktree", "", "add, defer: the worktree it belongs to, default: inferred in a repository with more than one worktree; all: shown to every worktree; list: only that worktree's items")
	mine := fs.Bool("mine", false, "list: open asks for the person, every project")
	all := fs.Bool("all", false, "list: every open item, every project")
	defaulted := fs.Bool("defaulted", false, "list: asks closed by their default")
	blocks := fs.String("task", "", "add: the task in another tafereel workspace this ask blocks, as WORKSPACE:ID from the links file; the answer is posted on it")
	hold := fs.Bool("hold", false, "add: keep the ask the person's (irreversible, spends money, touches security): the sweep never applies its default")
	snoozed := fs.Bool("snoozed", false, "list: only snoozed asks")
	full := fs.Bool("full", false, "list: print each item whole, as show does")
	asJSON := fs.Bool("json", false, "show, list: print every field as JSON")
	local := fs.Bool("local", false, "sweep: skip checks that need the network")
	owner := fs.String("owner", "", "inbox: the GitHub login whose repositories it reads")
	limit := fs.Int("limit", 10, "search: print at most this many matches")
	pos, err := parse(fs, args)
	if err != nil {
		return "", err
	}
	w := &ws{c: c}
	if cmd == "doctor" {
		return w.doctor()
	}
	// Without a workspace clone every write would look like an unreachable
	// remote and be spooled, and the spool would replay it as a duplicate of
	// the same write made again after setup.
	if _, err := os.Stat(c.clone); os.IsNotExist(err) {
		return "", fmt.Errorf("no asks workspace at %s: run setup/setup-workspace.sh from a clone of github.com/justinstimatze/asksweep, then retry", c.clone)
	}
	if cmd != "list" && cmd != "show" && cmd != "search" && cmd != "sweep" && cmd != "watch" && spool {
		if notes := w.replay(); notes != "" {
			defer func() { out = notes + out }()
		}
	}
	proj := *project
	if proj == "" && cmd != "sweep" && cmd != "inbox" && !(cmd == "list" && (*mine || *all)) && cmd != "answer" && cmd != "change" && cmd != "snooze" && cmd != "clarify" && cmd != "reply" && cmd != "watch" && cmd != "show" && cmd != "search" {
		if proj, err = c.projectHere(); err != nil {
			return "", err
		}
	}
	if proj != "" {
		if err := c.validProject(proj); err != nil {
			return "", err
		}
	}
	if *worktree == "" && (cmd == "add" || cmd == "defer") && *project == "" {
		*worktree = c.worktreeHere()
	}
	if *worktree != "" && !projectRe.MatchString(*worktree) {
		return "", fmt.Errorf("refused: %q is not a worktree name (lower case, digits, . _ -)", *worktree)
	}
	saveSpool := func(out string, err error) (string, error) {
		var down errDown
		if spool && errors.As(err, &down) {
			sargs := args
			if *worktree != "" { // replay runs elsewhere, where the worktree would infer differently
				sargs = append([]string{"--worktree", *worktree}, args...)
			}
			if serr := w.spool(cmd, sargs, proj); serr != nil {
				return "", fmt.Errorf("%v; and the spool failed: %v", err, serr)
			}
			return out + "spooled: tafereel is unreachable (" + down.msg + "); the next asks command replays it\n", nil
		}
		return out, err
	}
	switch cmd {
	case "add":
		if len(pos) != 1 || strings.TrimSpace(pos[0]) == "" {
			return "", errors.New(`add takes one question: asks add "<question>" --why "<what it blocks>"`)
		}
		if strings.TrimSpace(*why) == "" {
			return "", errors.New(`refused: no --why. Say what the answer unblocks, e.g. --why "the release waits on it"`)
		}
		if *due == "" {
			*due = c.today.AddDate(0, 0, 7).Format(time.DateOnly)
		} else {
			if _, err := time.Parse(time.DateOnly, *due); err != nil {
				return "", errors.New("refused: --due is YYYY-MM-DD")
			}
		}
		if err := validCheck(*check); err != nil {
			return "", err
		}
		if *blocks != "" {
			if err := c.validTask(*blocks); err != nil {
				return "", err
			}
		}
		choose, err := choices(*headline, opts, *recommend, *undo, *def)
		if err != nil {
			return "", err
		}
		out, err := saveSpool(w.add(proj, *worktree, pos[0], *why, *check, *due, *def, *blocks, *hold || cannotUndo(*undo), choose))
		if err == nil && len(opts) == 0 {
			out += "no options: " + c.person + " has to type the answer. Next time add --headline, 2 to 4 --option, --recommend and --undo (asks -h)\n"
		}
		return out, err
	case "defer":
		if len(pos) != 1 || strings.TrimSpace(pos[0]) == "" {
			return "", errors.New(`defer takes one piece of work: asks defer "<work>" --when "<event>" --days 14`)
		}
		if vague(*when) {
			return "", errors.New(`refused: --when must name the event that makes this doable ("after PR 12 merges", "once the API key is issued"), not "later"`)
		}
		if err := validCheck(*check); err != nil {
			return "", err
		}
		if *days != 0 && (*days < 3 || *days > 30) {
			return "", errors.New("refused: --days is 3..30")
		}
		if *check == "" && *days == 0 {
			return "", errors.New("refused: no check. For a PR trigger use --check pr-merged:org/repo#N; with no check, --days 3..30 is required")
		}
		return saveSpool(w.deferWork(proj, *worktree, pos[0], *when, *check, *days))
	case "done", "drop":
		if len(pos) < 1 {
			return "", fmt.Errorf("%s takes an id, e.g. asks %s L-17", cmd, cmd)
		}
		if id, err := taskID(pos[0]); err == nil && cmd == "done" && strings.HasPrefix(id, "a-") {
			return "", fmt.Errorf(`refused: %[1]s is an ask, and done would close it with no answer. Record the person's words with asks answer %[1]s "<their answer>", or close it unanswered with asks drop %[1]s "<why it no longer needs one>"`, shortID(id))
		}
		text := *note
		if cmd == "drop" {
			if len(pos) != 2 || strings.TrimSpace(pos[1]) == "" {
				return "", errors.New(`drop needs a reason: asks drop L-17 "<why it will not be done>"`)
			}
			text = pos[1]
		}
		return saveSpool(w.closeItem(proj, pos[0], cmd, text))
	case "link":
		if len(pos) != 2 {
			return "", errors.New("link takes an ask and the task it blocks: asks link A-17 acme-tasks:ENG-12")
		}
		if err := c.validTask(pos[1]); err != nil {
			return "", err
		}
		return saveSpool(w.linkTask(pos[0], pos[1]))
	case "answer":
		if len(pos) != 2 || strings.TrimSpace(pos[1]) == "" {
			return "", errors.New(`answer takes an id and the answer: asks answer A-17 "yes"`)
		}
		return saveSpool(w.answer(pos[0], pos[1]))
	case "change":
		if len(pos) != 2 || strings.TrimSpace(pos[1]) == "" {
			return "", errors.New(`change takes an answered ask and the new answer: asks change A-17 "no, wait for January"`)
		}
		return saveSpool(w.change(pos[0], pos[1]))
	case "clarify", "reply":
		if len(pos) != 2 || strings.TrimSpace(pos[1]) == "" {
			return "", fmt.Errorf(`%[1]s takes an id and the text: asks %[1]s A-17 "<text>"`, cmd)
		}
		if cmd == "reply" {
			return saveSpool(w.reply(pos[0], pos[1]))
		}
		return saveSpool(w.clarify(pos[0], pos[1]))
	case "snooze":
		if len(pos) < 2 {
			return "", errors.New(`snooze takes an id and a date: asks snooze A-17 2027-01-15 (or "jan 15", 3w, off)`)
		}
		day := ""
		if when := strings.Join(pos[1:], " "); !strings.EqualFold(when, "off") {
			if day, err = parseDay(when, c.today); err != nil {
				return "", err
			}
			// The spool keeps the date, not "3w", which would move by the replay.
			args = []string{pos[0], day}
		}
		return saveSpool(w.snooze(pos[0], day))
	case "watch":
		if len(pos) > 0 {
			return "", errors.New("watch takes no arguments")
		}
		return w.watch()
	case "search":
		if len(pos) != 1 || strings.TrimSpace(pos[0]) == "" {
			return "", errors.New(`search takes one quoted string of words: asks search "review key deploy bot"`)
		}
		if *limit < 1 {
			return "", fmt.Errorf("refused: --limit is %d, and search prints at least 1 match", *limit)
		}
		return w.searchCmd(pos[0], *limit)
	case "show":
		if len(pos) != 1 {
			return "", errors.New("show takes one id: asks show A-17")
		}
		return w.show(pos[0], *asJSON)
	case "list":
		if *full && *asJSON {
			return "", errors.New("list takes --full or --json, not both")
		}
		return w.list(proj, *worktree, *mine, *all, *defaulted, *snoozed, *full, *asJSON)
	case "sweep":
		notes := w.replay()
		out, err := w.sweep(*local)
		return notes + out, err
	case "inbox":
		return w.inbox(*owner, proj)
	}
	return "", fmt.Errorf("unknown command %q; asks -h lists them", cmd)
}

// printable drops the control characters an item's text can carry, so none
// of them reaches a terminal as an escape sequence.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

// parse lets flags come before or after the positional arguments. Everything
// after -- is positional, so an answer may start with a dash.
func parse(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, fmt.Errorf("%v; asks -h lists the flags", err)
		}
		if n := len(args) - fs.NArg(); n > 0 && args[n-1] == "--" {
			return append(pos, fs.Args()...), nil
		}
		args = fs.Args()
		if len(args) == 0 {
			return pos, nil
		}
		pos = append(pos, args[0])
		args = args[1:]
	}
}

func validCheck(spec string) error {
	if spec == "" {
		return nil
	}
	if err := chk.Validate(spec); err != nil {
		return fmt.Errorf("--check %v", err)
	}
	return nil
}

var vagueWhens = map[string]bool{"": true, "later": true, "someday": true, "tbd": true, "eventually": true,
	"soon": true, "sometime": true, "next time": true, "when possible": true, "when there is time": true, "asap": true}

func vague(when string) bool {
	return vagueWhens[strings.Trim(strings.ToLower(strings.TrimSpace(when)), ".!")]
}

// short ids: a task a-17 shows as A-17, and either spelling is accepted.
func taskID(id string) (string, error) {
	id = strings.ToLower(strings.TrimSpace(id))
	k, n, ok := strings.Cut(id, "-")
	if _, err := strconv.Atoi(n); !ok || err != nil || (k != "a" && k != "l") {
		return "", fmt.Errorf("%q is not an asks id; ids look like A-17 or L-17", id)
	}
	return id, nil
}

func shortID(id string) string { return strings.ToUpper(id) }
