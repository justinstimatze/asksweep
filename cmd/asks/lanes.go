package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// reachable checks the remote answers before a write, so a write that
// cannot be published is spooled before anything is written. Publishing a
// lane and refusing a forked one are tafereel's: its sync before every write
// pushes this clone's pending events and fails with "lane forked" when another
// clone wrote as the same agent.
func (w *ws) reachable() error {
	ctx := w.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	cmd := exec.CommandContext(ctx, "git", "-C", w.c.clone, "ls-remote", "--exit-code", "origin", "refs/tafereel/policy*")
	cmd.WaitDelay = 100 * time.Millisecond
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return errDown{msg: "no answer from the remote in time"}
	}
	if err != nil {
		return errDown{msg: firstLine(strings.TrimSpace(string(out)))}
	}
	return nil
}

func firstLine(s string) string { l, _, _ := strings.Cut(s, "\n"); return l }

// doctor refuses when the clone is missing (setup makes it), else syncs the
// clone with the remote and replays the write spool.
func (w *ws) doctor() (string, error) {
	if _, err := os.Stat(w.c.clone); os.IsNotExist(err) {
		return "", fmt.Errorf("no clone at %s; re-run setup/setup-workspace.sh, which clones it", w.c.clone)
	}
	if _, err := w.tf("sync", "asks"); err != nil {
		return "", fmt.Errorf("sync failed: %w", err)
	}
	n := w.spoolLen()
	w.replay()
	return fmt.Sprintf("ok: synced with the remote; spool %d before, %d after\n", n, w.spoolLen()), nil
}

type spooled struct {
	Cmd     string   `json:"cmd"`
	Args    []string `json:"args"`
	Project string   `json:"project"`
	At      int64    `json:"at"`
}

func (w *ws) spoolPath() string { return filepath.Join(w.c.state, "spool.jsonl") }

func (w *ws) spool(cmd string, args []string, proj string) error {
	if err := os.MkdirAll(w.c.state, 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(w.spoolPath(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	b, _ := json.Marshal(spooled{cmd, args, proj, time.Now().Unix()})
	_, err = f.Write(append(b, '\n'))
	return err
}

func (w *ws) spoolLen() int {
	b, _ := os.ReadFile(w.spoolPath())
	return strings.Count(string(b), "\n")
}

// replay runs each spooled write once more, under the spool's lock. A write
// that is still unreachable stays; one that ran or was refused leaves, and a
// refusal is kept in spool.rejected with its reason. It returns what
// ASKS_ON_ANSWER reported for the answers it sent, "" when nothing failed.
func (w *ws) replay() string {
	var notes strings.Builder
	f, err := os.OpenFile(w.spoolPath(), os.O_RDWR, 0o600)
	if err != nil {
		return ""
	}
	defer f.Close()
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX) != nil {
		return ""
	}
	raw, _ := os.ReadFile(w.spoolPath())
	var keep []string
	for _, l := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var s spooled
		if l == "" || json.Unmarshal([]byte(l), &s) != nil {
			continue
		}
		args := s.Args
		if s.Project != "" {
			args = append([]string{"--project", s.Project}, args...)
		}
		out, err := dispatch(w.c, s.Cmd, args, false)
		if i := strings.Index(out, onAnswerFailed); i >= 0 {
			notes.WriteString(out[i:])
		}
		var down errDown
		switch {
		case err == nil:
		case asDown(err, &down):
			keep = append(keep, l)
		default:
			if r, ferr := os.OpenFile(filepath.Join(w.c.state, "spool.rejected"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); ferr == nil {
				fmt.Fprintf(r, "%s\t%s\n", l, err)
				r.Close()
			}
		}
	}
	out := strings.Join(keep, "\n")
	if out != "" {
		out += "\n"
	}
	_ = f.Truncate(0)
	_, _ = f.WriteAt([]byte(out), 0)
	return notes.String()
}

func asDown(err error, d *errDown) bool { return errors.As(err, d) }
