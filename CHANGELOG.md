# Changelog

## v0.2.1

- `asks inbox` no longer files an issue again after you drop or answer its question, unless there is
  new activity on it.
- `asks hook`, `asks hook-ask`, `asks hook-answer` and `asksweep` now strip escape sequences from item
  text, as the other commands already did.
- Closing the terminal of `asks watch` just after answering could lose the answer, mostly on a busy
  machine. It is now saved.

## v0.2.0

- `asks done` closes loose ends only. Close a question with `asks answer`, or `asks drop` when nobody
  answered it. `asks` now needs tafereel v0.2.9.
- `asks watch` shows every open question, from all projects, in one terminal pane. Enter opens one,
  a number or Enter answers it, and `u` takes the answer back for two minutes. You can also change
  an answer after it is saved, there or with `asks change`.
- `asks add` takes options: a headline, two to four choices with what each one leads to, a
  recommendation, and how to undo it.
- `asks clarify` sends a question back to the agent for more, and `asks reply` answers it.
  `asks snooze` puts one off until a date. A default is not taken meanwhile.
- `asks search` finds earlier questions and their answers. With `asks hook-ask` installed, an agent
  about to ask something you already answered sees that answer first.
- Your answers reach the agent: `asks hook` opens a session with those from the last two days,
  `asks hook-answer` ties an answer typed in chat to its question, and `ASKS_ON_ANSWER` runs a
  command of yours after each one.
- Several machines can share one workspace, each writing as its own agent: see
  `setup/join-machine.sh`. Run `setup/setup-workspace.sh` again on an existing workspace so each
  machine can close what another filed.
