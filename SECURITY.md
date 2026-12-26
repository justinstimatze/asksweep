# Security

## Reporting a vulnerability

Email **justin@justinstimatze.com** with `asksweep-security` in the subject.
Please do not file public issues for suspected vulnerabilities.

## Threat model

`asks` and `asksweep` run locally as you.

**What they run.** A check is never handed to a shell. Each kind validates its argument against a
strict pattern, refuses shell metacharacters, and runs a fixed argv in its own process group,
killed on timeout: `git` (`git-contains`), `gh pr view` (`pr-merged`), and
`doppler secrets --only-names` (`doppler`), which asks for secret names only, so no value is
fetched. `linear-state` makes one HTTPS request to the Linear API. `asks` also runs `tafereel` and
`git` on its own workspace clone, and `gh auth token` when posting an answer to a linked workspace
over HTTPS; that token goes to the tafereel process in its environment and is never written down.
After an answer, `asks` runs the command you set in `ASKS_ON_ANSWER`, if any, and after a question
back to the asker the one in `ASKS_ON_CLARIFY`. Neither goes through a shell; the item's text reaches
them only as JSON on stdin.

**What they read.** The tafereel workspace clone, the hook event JSON on stdin, the links file,
the end of the session transcript that event names (`asks hook-answer`, to see which ask your message
answers), and for `linear-state` a token from `LINEAR_API_TOKEN` or `LINEAR_API_KEY` (or, for `asksweep`,
the `.mcp.json` named by `-linear-mcp`). `asksweep` reads the markdown file it sweeps.

**What they write.** `asks` writes signed events to the workspace through tafereel, and a spool,
locks and a last-sweep time under `ASKS_STATE` (mode 0600, directory 0700). `setup-workspace.sh`
writes keys under `~/.config/tafereel` with mode 0600. `asksweep` rewrites its file in place
through a temporary file and a rename, appends each removal to `<file>.sweep.log`, and keeps a
cache of network-check times in your user cache directory.

**Keys.** Anyone who can read the agent keys can file, close and answer items as `asks@<you>` and
`sweep@<you>`; anyone who can read your person key can grant new agents. Keep them in your home
directory with your own permissions and back them up off the machine: tafereel's history is
signed, and a lost key can only be retired and re-granted.

**What they emit.** Escape sequences and control characters are dropped from item text before it is
printed or drawn. `--json` output escapes them. The hooks put item text into the agent's context: `asks hook` at session start, `asks hook-ask`
before a question, and `asks hook-answer` when you send a message. That
text is whatever was filed, so the workspace is prompt input, owed the trust you give a
`CLAUDE.md` file. Share one only with people whose items you would let steer your agent. A
workspace remote holds every item ever filed; keep it private.

**What the workspace records about you.** Every close (`asks done`, `asks drop`, `asks answer`)
writes the absolute path of the checkout or directory it was run in into the workspace history,
alongside the project name. Anyone who shares the workspace through `ASKS_REMOTE` can read those
paths, which can include your login name and directory layout.
