package main

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// onAnswerLimit is how long ASKS_ON_ANSWER may run.
const onAnswerLimit = 5 * time.Second

// onAnswer runs ASKS_ON_ANSWER after ask t was answered with text, giving it
// the item's JSON, as show --json prints it, on stdin. The setting is a
// program and its arguments, split at spaces and run with no shell; nothing
// from the item is ever part of the command line. The answer is already
// saved, so a failure is only reported: it returns "" or one line saying
// what went wrong.
func (w *ws) onAnswer(t task, text string) string {
	return w.tell(w.c.onAnswer, onAnswerFailed, t, func(it *item) {
		it.Answer, it.Was, it.Status, it.PastDue, it.Snoozed = text, w.was, "closed", false, ""
	})
}

// tell runs command with the item's JSON, after change, on stdin.
func (w *ws) tell(command, failed string, t task, change func(*item)) string {
	argv := strings.Fields(command)
	if len(argv) == 0 {
		return ""
	}
	it := w.item(t)
	change(&it)
	in, err := encode(it)
	if err != nil {
		return failed + err.Error() + "\n"
	}
	ctx, cancel := context.WithTimeout(context.Background(), onAnswerLimit)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Stdin = strings.NewReader(in)
	// Its own process group, so the limit ends its children too.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 100 * time.Millisecond
	out, err := cmd.CombinedOutput()
	switch {
	case ctx.Err() != nil:
		return fmt.Sprintf("%sstopped after %s\n", failed, onAnswerLimit)
	case err == nil || errors.Is(err, exec.ErrWaitDelay): // it exited 0 and left a child holding its output
		return ""
	}
	msg := err.Error()
	if l := oneLine(clean(string(out))); l != "" {
		msg += ": " + l
	}
	return failed + msg + "\n"
}

const (
	onAnswerFailed  = "the answer is saved, but ASKS_ON_ANSWER failed: "
	onClarifyFailed = "the question is saved, but ASKS_ON_CLARIFY failed: "
)
