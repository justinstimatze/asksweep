# asksweep

`asks` keeps a per-project list of what your coding agent is waiting on: decisions only you can
make, and work it put off. Each item closes by itself when the thing it was waiting for happens: a
file appears, a pull request merges, a secret gets set. It is for people who run Claude Code or a
similar agent across several projects and lose these in chat that has scrolled away.

`asks watch` shows every open question, from all projects, in one terminal pane, and takes your
answers there:

![asks watch: three questions from three projects, answered with a few keys](docs/watch.gif)

An agent that hits a decision it can't make, or a job it can't do yet, usually says so once in
chat. With `asks`, it files the item first: an **ask** is a question for you, and a **loose end** is
work put off until some event. The next session in that project opens on the open items, and you
can answer from any session or from the pane. An ask you never answer settles to the default it was filed with once
it is past due, so nothing waits on you forever; an ask added with `--hold` never settles on its
own and stays yours to answer.

```
$ asks add "Postgres or SQLite?" --why "the schema waits on it" --default "SQLite"
ok A-1 (myapp), asked alice
no options: alice has to type the answer. Next time add --headline, 2 to 4 --option, --recommend and --undo (asks -h)
$ asks defer "Publish the docs" --when "once docs/index.md exists" --check file:~/src/myapp/docs/index.md
ok L-2, closes when file:~/src/myapp/docs/index.md passes
$ asks list
A-1 · myapp · 0d · due 2026-12-15 · Postgres or SQLite?
L-2 · myapp · 0d · check file:~/src/myapp/docs/index.md · Publish the docs (when: once docs/index.md exists)
```

`alice` is the person asks are for: `ASKS_PERSON`, by default your login name. A **sweep**
(`asks sweep`, run by hand or from cron) runs each item's check and closes the ones whose check
passes, here L-2 once the file exists, and applies the default of each ask that is past due.

`asks` stores items in [tafereel](https://github.com/justinstimatze/tafereel), a tracker that
keeps its data in a git repository, and needs it installed. `asksweep`, the other program in this
repository, needs nothing: it runs the same checks over a plain markdown file (see
[below](#asksweep-the-same-checks-on-a-markdown-file)).

An ask filed with options can be answered with one key; [this
example](#asking-so-it-can-be-answered-with-one-key) has all the flags.

## Install

Requires Go 1.26 or later, git, [jq](https://jqlang.github.io/jq/) only for the optional
`setup-objectives.sh`, and tafereel. Linux or macOS.

The setup script is not installed by `go install`, so clone the repository first:

    go install github.com/justinstimatze/tafereel/cmd/tafereel@v0.2.9
    git clone https://github.com/justinstimatze/asksweep && cd asksweep
    make install        # installs asks and asksweep, with the version from the git tag

Then, before the first `asks add`, make the workspace once:

    ./setup/setup-workspace.sh

It makes a person key if you have none, a local workspace repository (set `ASKS_REMOTE` to a
private git remote to share one across machines), a clone of it, and two agent keys: `asks@<you>`
files and closes items, `sweep@<you>` runs the sweep. It prints the keys to back up. Until it has
run, `asks add` and the other commands fail and say to run it.

## Quickstart

From inside any git repository (the project name is the repository's name, `myapp` here), run the
three commands from the top of this page, then:

    asks answer A-1 "Postgres"      # from any project
    asks sweep                      # nothing closes yet: the file is not there
    mkdir -p ~/src/myapp/docs && touch ~/src/myapp/docs/index.md
    asks sweep                      # closes L-2 now that the file exists

`asks list` prints one line per open item:

    A-1 · myapp · 0d · due 2026-12-15 · Postgres or SQLite?
    L-2 · myapp · 0d · check file:~/src/myapp/docs/index.md · Publish the docs (when: once docs/index.md exists)

Long questions are cut there. `asks show A-1` prints one item whole, from any project: the full
question, its `--why`, default, due date, hold, check and linked task, who raised it and when, and
any comments. `asks list --mine --full` prints every open ask that way, and `--json` gives the same
fields as an array.

## Hooking it into Claude Code

Register `asks hook` at SessionStart in `~/.claude/settings.json`, alongside any hooks already
there:

```json
{
  "hooks": {
    "SessionStart": [{ "hooks": [{ "type": "command", "command": "asks hook", "timeout": 5 }] }],
    "UserPromptSubmit": [{ "hooks": [{ "type": "command", "command": "asks hook-answer", "timeout": 5 }] }],
    "PreToolUse": [{ "matcher": "AskUserQuestion", "hooks": [{ "type": "command", "command": "asks hook-ask", "timeout": 5 }] }]
  }
}
```

`asks hook-ask` runs before each AskUserQuestion. It searches the session's project's answered asks
in the local clone for each question and, when one matches, gives the agent the earlier question and
its answer, ending "If this is a new question, continue." Only asks closed with an answer or a
default count; another project's answers are never shown. It never blocks the question, and it
prints nothing when no answered ask matches, when reading the clone takes over 1.5 s, or when
anything fails.

`asks hook-answer` runs when you send a message. If this session filed an ask lately, or its last
reply named one, and it is still open, the agent is told to close it when your message answers it.
Without it, what you answer in the chat keeps waiting in `asks watch`.

`asks hook` opens a session with the answers this checkout's asks got in the last two days, so an
answer given while no session was running still reaches one. It reads the local clone only, so it never waits on the network, and prints nothing when
there is nothing to say. Otherwise it shows the project's open asks (at most eight of this
checkout's), up to three loose ends, and one line for you when your own count changed, your
oldest ask is over a week old, or the sweep has not run in three hours. Any error makes it silent;
it never blocks a session.

Then tell the agent when to use it, in `~/.claude/CLAUDE.md`:

```markdown
- Record any question that needs my decision, and any work you defer that has no other home,
  with `asks` before you raise it in chat. A decision: `asks add "<question>" --why "<what it
  unblocks>"` with `--headline`, 2 to 4 `--option "<label>: <what happens>"`, `--recommend` and
  `--undo`, so I can answer with one key. When an ask says it waits on its asker, answer my question
  with `asks reply <id> "<text>"`. Deferred work: `asks defer "<work>" --when "<the event that makes it doable>"`
  with `--check KIND:ARG` or `--days 3..30`. `asks -h` lists the check kinds. Close what you
  settle with `asks done <id>` (loose ends) or `asks drop <id> "<why>"`. When I answer an ask in
  chat, run `asks answer <id> "<my answer>"`. Before asking, run `asks search "<words>"`;
  `asks show <id>` prints one whole, with its answer.
```

Run the sweep on a schedule, for example hourly from cron. Cron's `PATH` is minimal and does not
include `~/go/bin`, where `go install` puts both `asks` and `tafereel`, so set it in the crontab
with a literal path, since cron does not expand `$HOME` there (or point `ASKS_TAFEREEL` at the
tafereel binary):

    PATH=/home/you/go/bin:/usr/local/bin:/usr/bin:/bin
    0 * * * * asks sweep

## Watching: `asks watch`

`asks watch` keeps every open ask for you, from all projects, in one terminal pane, and takes your
answers there. It is made for a small tmux pane (61 columns by 12 lines; it works at 30 by 5):

```
NEEDS YOU  12 open, 2 overdue · read 14:02
>late  2314 harbor: Job queue on the small box
 late  2320 · Keep finished queue rows
 today 2301 lantern: Beta notes and the audio fault
 01-05 2307 orchard: Which irrigation plan for the south fie…
+8 more ↑0 ↓8 · enter review · a answer · / find · ? keys
```

Overdue asks and those due today come first. After that, asks of one project follow each other
(only the first names it), and related ones are neighbours.

Enter opens the review at the selected ask: one ask at a time, whole. The recommended choice is
marked: Enter takes it and opens the next ask, ↑ ↓ mark another, and a number takes that one directly.

```
1/12 harbor A-2314 · late 12-20 · asked 12-17
Job queue on the small box
Postgres or SQLite for the job queue? Today one process
writes. The nightly import will be a second writer.
Why: the release; the schema waits on it
Undo: a day's work to move later
1 SQLite (recommended)
  one file to back up; the import blocks it for up to 4 s
2 Postgres
  no blocking; one more service to run and update
Recommended: one box and one import a night
↑↓ enter or 1-2 choose · a words · ← → asks · ? keys
```

| key                         | what it does                                                                   |
| --------------------------- | ------------------------------------------------------------------------------ |
| Enter                       | open the selected ask; in the review, take the marked choice                   |
| `1` to `5`                  | in the review: take that choice, and go on to the next ask                     |
| up, down, `j`, `k`          | move in the list; in the review, mark a choice                                 |
| right, left, `l`, `h`, Tab  | in the review: the next ask, the one before                                    |
| space, PgUp, PgDn, `g`, `G` | scroll, and go to either end                                                   |
| `/`                         | narrow the list to asks with these words; Esc shows all again                  |
| `a`                         | answer in your own words; in the review, `1 but after Friday` adds to choice 1 |
| `m`                         | ask for more; Enter alone asks whether it is still needed. It waits for its asker |
| `s`                         | snooze it: `2027-01-15`, `jan 15`, `3w`, or Enter alone for tomorrow           |
| `u`                         | undo the last thing not saved yet, then the one before it                      |
| `2314 yes`                  | from the list: answer A-2314; an id alone opens it                             |
| `r`                         | read again now                                                                 |
| Esc, `q`                    | back to the list; `q` in the list quits, once your answers are saved           |
| `?`                         | every key                                                                      |

Asks you answered stay at the end of the list as `done`, with your answer. Open one, or press `←` in the
review, to change it, saved or not; `asks change <id> "<answer>"` does the same. The agent is told the
new answer, and `ASKS_ON_ANSWER` gets both.

What you decide is saved two minutes later, or when you quit or the pane is closed; until then `u`
takes it back. A choice counts once what it does has been on the screen. On an ask filed with
`--hold`, and on one with no recommendation, nothing is marked at first, so Enter alone can't answer
it. Keys count however fast you press them; pasted text and a key held down don't.

An ask filed without options shows its whole question. It offers yes and no only when it is plainly
a yes/no question, and its default, if it has one, as a choice.

The list is read again every minute and after each save. When a read fails or the workspace
remote can't be reached, the list stays and its first line says NOT UPDATED. With no terminal on
stdin or stdout, `asks watch` prints the list once and exits.

### Asking so it can be answered with one key

```
asks add "Postgres or SQLite for the job queue? Today one process writes. The nightly import will be a second writer." \
  --why "the release; the schema waits on it" \
  --headline "Job queue on the small box" \
  --option "SQLite: one file to back up; the import blocks it for up to 4 s" \
  --option "Postgres: no blocking; one more service to run and update" \
  --recommend "one box and one import a night" \
  --undo "a day's work to move later"
```

Give 2 to 4 options, each a label, a colon and what happens if it is chosen, the recommended one
first. `--recommend` says why; when nothing speaks for one of them, write `--recommend "none: <what
nobody knows yet>"`. `--undo cannot` makes the ask a held one. A `--default` must then be one of the
labels. Options without a consequence, with an empty label such as "it depends", or that repeat each
other are refused. The answer is saved as the label and its consequence.

The headline, options, recommendation and undo are sections of their own on the item. An `asks` from
before them passes over them and shows the question, why and default as it always did.

### Asking for more

`m`, or `asks clarify A-17 "<what you need to know>"`, leaves the ask open and marks it as waiting on
its asker. It moves to the end of the list, its default is not taken, and the next session in its
project is told. `asks reply A-17 "<text>"` answers it and brings the ask back, with both shown under
the question. To tell running sessions at once, set `ASKS_ON_CLARIFY` to a command: it gets the same
JSON as `ASKS_ON_ANSWER` below, with your question in `needs_context`.

### Snoozing

`asks snooze A-17 2027-01-15` (or `"jan 15"`, `3w`) does the same as `s`. A snoozed ask stays open
but leaves `asks watch` and `asks list --mine`, and new sessions are not shown it, until that date.
The sweep does not apply its default before the date or on it; if the ask is past due by then, its
default applies the day after. Its check still runs, and closes it if it passes. `asks list --mine
--snoozed` lists what you put off, and `asks snooze A-17 off` brings one back.

### Telling a session its answer

Set `ASKS_ON_ANSWER` to a command, and it runs after every answer you give, from `asks watch` or
`asks answer`, with the ask as JSON on stdin. It gets the fields `asks show --json` prints, among
them `id`, `project`, `worktree`, `raised_by`, `text` (the question) and `answer`, and `answer_was`
when you changed an answer given before. The value is a
program and its arguments, split at spaces and run with no shell; `~/` is expanded in the config
file only, at the start of the value. It has five seconds, and then it is stopped. If it fails you
are told, and the answer stays saved. It does not run for a default the sweep applies.

## Items

- An **ask** (`A-17`) is a question for you. It is due seven days out unless `--due` says
  otherwise. Past its due date, the sweep answers it with its `--default` and marks it
  defaulted (`asks list --defaulted` shows those). An ask with no default shows PAST DUE until
  someone answers it. `--hold` marks an ask that must stay yours (it is irreversible, spends
  money, or touches security): the sweep never applies its default, and once past due it lists
  first as OVERDUE.
- A **loose end** (`L-17`) is deferred work. `--when` must name the event that makes it doable;
  "later" and "someday" are refused. It needs a `--check` that will close it, or `--days 3..30`
  after which it expires unless touched.

`asks done` closes loose ends only. On an ask it is refused with a pointer to `asks answer <id>
"<their words>"`, so an answer is never lost to a bare close; an ask nobody answered closes with
`asks drop`.

`asks search "<words>"` finds items, open or closed, in every project, whose question, why, answer,
close note or comments hold most of the words (rare words count for more), and prints each with its
answer. `asks add` searches the project's answered asks for the new question and prints any that
match, with their answers, before it files.

`asks done` and `asks drop` refuse another project's items unless given `--project NAME`. Every
close records the project it came from and the absolute path of the checkout (or directory) it was
run in. Anyone who shares the workspace through `ASKS_REMOTE` can read that path in the workspace
history.

## Check kinds

A check is `KIND:ARG`. It is validated when it is written, and runs a fixed, read-only command
with no shell; an unknown kind or an argument with shell metacharacters is refused.

| kind           | form                                     | settled when                                          | needs                                                       |
| -------------- | ---------------------------------------- | ----------------------------------------------------- | ----------------------------------------------------------- |
| `file`         | `file:<absolute or ~/ path>`             | the path exists                                       | nothing                                                     |
| `git-contains` | `git-contains:<repo dir>:<ref>:<target>` | the commit is an ancestor of the ref, or the path exists at it | git                                                |
| `pr-merged`    | `pr-merged:<owner/repo>#<n>`             | the pull request is merged                            | the [GitHub CLI](https://cli.github.com), logged in         |
| `gh-replied`   | `gh-replied:<owner/repo>#<n>`            | the issue or pull request is closed, or the owner wrote its last comment (a review does not count) | the GitHub CLI, logged in |
| `doppler`      | `doppler:<project>/<config>/<KEY>`       | the secret name exists (its value is never fetched)  | the [Doppler CLI](https://docs.doppler.com/docs/cli), logged in |
| `linear-state` | `linear-state:<ID>=<State>[,<State>...]` | the Linear issue is in one of the states              | `LINEAR_API_TOKEN` (or `LINEAR_API_KEY`)                    |

The last four are optional and need the network; `asks sweep --local` skips them. A check that
cannot run (a missing CLI, no token, a timeout) is reported as a check error and leaves the item
open.

## Outside issues and pull requests

GitHub notifies you of a new issue only on a repository you watch, and many owners watch none of
their own. `asks inbox --owner <login>` searches every repository of that login for open issues
and pull requests opened by someone else (bots excluded) and files a held ask for each one the
owner has not had the last word on, with a `gh-replied` check, so the sweep closes it once you
reply there or it is closed. A second run files nothing it filed already, and one you
dropped or answered comes back only after new activity on GitHub. Each ask goes to the
project named like its repository, or to `--project` when there is no such project:

    asks inbox --owner alice --project github

Run it weekly from cron beside the sweep. It makes one search call, then two calls per new item,
a second apart.

## Projects and worktrees

The project is the name of the git repository you run `asks` in. Every linked worktree of a
repository resolves to its main checkout, so all worktrees share one list. In a repository with
more than one worktree, each item is also tagged with the checkout it was filed from (`main` for
the main checkout, else the worktree's directory name), and the hook leads with that checkout's
items. `--worktree all` files an item every worktree is shown.

To name projects by directory rather than by repository, set `ASKS_ROOT`: the project is then the
directory directly under the root that you are in, git repository or not, and `asks` refuses to
run outside the root. `ASKS_GROUPS` names directories under the root that hold projects rather
than being one, so `$ASKS_ROOT/work/api` is project `api` with `ASKS_GROUPS=work`.

## Config

Every setting is an environment variable, and none is required. Settings can also live in a
config file, one `KEY=value` per line, so cron, hooks and shells all read the same values without
each exporting them. The file is `$ASKS_CONFIG`, else `$XDG_CONFIG_HOME/asks/config`, else
`~/.config/asks/config`. An environment variable overrides the file, a value starting with `~/`
is under your home directory, and lines starting with `#` are comments:

```
ASKS_PERSON=robin
ASKS_TAFEREEL=~/go/bin/tafereel
ASKS_ROOT=~/code
ASKS_GROUPS=work
```

| variable        | default                              | what it is                                                    |
| --------------- | ------------------------------------ | ------------------------------------------------------------- |
| `ASKS_PERSON`   | your login name, lower case          | who asks are for; set it before setup, which uses it              |
| `ASKS_TAFEREEL` | `tafereel` on `PATH`                 | the tafereel binary                                            |
| `ASKS_CLONE`    | `~/.local/share/tafereel/asks`       | the workspace clone                                            |
| `ASKS_KEYS`     | `~/.config/tafereel/asks`            | agent keys and the roots file                                  |
| `ASKS_STATE`    | `~/.local/state/asks`                | write spool, locks, last-sweep time                            |
| `ASKS_ROOT`     | unset                                | name projects by directory under this root (see above)         |
| `ASKS_AGENT`    | `asks`                               | this machine's writer; a second machine needs its own (`setup/join-machine.sh`) |
| `ASKS_GROUPS`   | unset                                | comma-separated directories under the root that hold projects  |
| `ASKS_LINKS`    | `~/.config/tafereel/asks/links`      | other tafereel workspaces `--task` can post answers to         |
| `ASKS_ON_ANSWER` | unset                               | a command run after each answer, given the ask as JSON (see above) |
| `ASKS_ON_CLARIFY` | unset                              | the same, after each question back to an asker                |

A write that can't reach the workspace remote is spooled under `ASKS_STATE` and replayed by the
next write or sweep; `asks doctor` syncs the clone and replays the spool by hand.

`ASKS_TODAY` (a `YYYY-MM-DD` date) is read only so the tests can fix the date; it is not a setting.

### Posting answers to a blocked task (optional)

If your agents also track work in another tafereel workspace, `asks add --task WS:ID` (or
`asks link A-17 WS:ID` later) names the task an ask blocks, and its answer, or the default the
sweep applies, is posted there as a comment. Each workspace is one line of the links file:

    <name> <https clone URL or repository path> <signer id> <key file> <roots file>

An `https` URL takes a GitHub token from `gh auth token` at the moment of posting.

## asksweep: the same checks on a markdown file

`asksweep` needs no tafereel. It sweeps a markdown file of asks (`$ASKSWEEP_FILE`, default
`~/open-asks.md`) and deletes each line whose check passes, logging the removal to
`<file>.sweep.log`:

    - **2026-12-07 · myapp · Postgres or SQLite?** The schema waits. <!-- settled: file:~/src/myapp/db/schema.sql -->
    - **2026-12-07 · myapp · Keep the beta banner?** <!-- expires: 2026-12-20 -->

A line past its `expires:` date is reported as stale and kept. `asksweep -hook` prints only when
something changed, errored or went stale, for use as a SessionStart hook.

| flag          | default                              | what it does                                                     |
| ------------- | ------------------------------------ | ---------------------------------------------------------------- |
| `-file`       | `$ASKSWEEP_FILE`, else `~/open-asks.md` | the markdown file to sweep                                    |
| `-dry-run`    | off                                  | run the checks and report; change nothing (file, log, cache)     |
| `-hook`       | off                                  | SessionStart mode: print only when something changed, is stale or errored |
| `-timeout`    | `3s`                                 | per-check timeout                                                |
| `-budget`     | `4s`                                 | total time budget for all checks                                 |
| `-net-ttl`    | `30m`                                | skip a network check that ran within this window                 |
| `-cache`      | `<user cache dir>/asksweep/state.json` | where the network-check times are kept                         |
| `-linear-mcp` | unset                                | a `.mcp.json` to read a Linear token from when `LINEAR_API_TOKEN` and `LINEAR_API_KEY` are unset |
| `-version`    | off                                  | print the version                                                |

## Security

Checks run fixed commands, never a shell, but `asks` and `asksweep` do run git, gh and doppler as
you, and the hook's output is prompt input. See [SECURITY.md](SECURITY.md).

## License

MIT
