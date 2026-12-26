package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// offline runs do with the workspace remote gone.
func (f *fixture) offline(do func()) {
	f.t.Helper()
	remote := run(f.t, f.clone, nil, "git", "remote", "get-url", "origin")
	run(f.t, f.clone, nil, "git", "remote", "set-url", "origin", filepath.Join(f.dir, "gone.git"))
	do()
	run(f.t, f.clone, nil, "git", "remote", "set-url", "origin", strings.TrimSpace(remote))
}

func TestTheLastOfTwoAnswersGivenOfflineWins(t *testing.T) {
	f := newFixture(t)
	id := idOf(t, f.must("proj1", "add", "Delete it?", "--why", "the disk is full"))
	f.offline(func() {
		f.must("proj1", "answer", id, "yes")
		f.must("proj1", "answer", "--", strings.ToLower(id), "no, stop")
	})
	if out := f.must("proj1", "doctor"); strings.Contains(out, "NOT saved") {
		t.Fatalf("doctor: %s", out)
	}
	if out := f.must("proj1", "show", id); !strings.Contains(out, "answer: no, stop") {
		t.Fatalf("show: %s", out)
	}
}

func TestAQueuedWriteThatIsRefusedIsReported(t *testing.T) {
	f := newFixture(t)
	id := idOf(t, f.must("proj1", "add", "Delete it?", "--why", "the disk is full"))
	f.offline(func() { f.must("proj1", "snooze", id, "3w") })
	b, _ := os.ReadFile(filepath.Join(f.dir, "state", "spool.jsonl"))
	if err := os.WriteFile(filepath.Join(f.dir, "state", "spool.jsonl"), []byte(strings.ReplaceAll(string(b), id, "A-999")), 0o600); err != nil {
		t.Fatal(err)
	}
	if out := f.must("proj1", "doctor"); !strings.Contains(out, "NOT saved: asks snooze A-999") {
		t.Fatalf("doctor: %s", out)
	}
}

func TestAnAddAfterADoubleDashSurvivesTheSpool(t *testing.T) {
	f := newFixture(t)
	f.offline(func() {
		f.must("proj1", "add", "--worktree", "moon", "--why", "the release waits", "--", "-Wall for the build?")
	})
	if out := f.must("proj1", "doctor") + f.must("proj1", "list"); !strings.Contains(out, "-Wall for the build?") {
		t.Fatalf("lost: %s", out)
	}
}

func TestADefaultIsNotShownAsThePersonsAnswer(t *testing.T) {
	f := newFixture(t)
	id := idOf(t, f.must("proj1", "add", "Delete it?", "--why", "the disk is full", "--default", "yes", "--due", "2026-01-02"))
	f.must("proj1", "sweep", "--local")
	if out := f.must("proj1", "hook"); !strings.Contains(out, id+" · Delete it? → default taken, nobody answered: yes") {
		t.Fatalf("hook: %s", out)
	}
}

// A change that stops after reopening the ask leaves it with its old answer
// and no open question.
func TestAChangeThatStoppedHalfwayStaysWithThePerson(t *testing.T) {
	f := newFixture(t)
	id := idOf(t, f.must("proj1", "add", "Delete it?", "--why", "the disk is full", "--default", "yes", "--due", "2026-01-02"))
	f.must("proj1", "answer", id, "no")
	f.reopen(id)
	f.must("proj1", "sweep", "--local")
	if out := f.must("proj1", "list", "--mine"); !strings.Contains(out, id) {
		t.Fatalf("list --mine: %s", out)
	}
	f.must("proj1", "answer", id, "later")
	if out := f.must("proj1", "show", id); !strings.Contains(out, "answer: later") {
		t.Fatalf("show: %s", out)
	}
}

// reopen opens a closed ask again as the asks agent, as change does first.
func (f *fixture) reopen(id string) {
	f.t.Helper()
	run(f.t, f.dir, nil, tafereelBin(f.t), "reopen", "-repo", f.clone, "-roots", filepath.Join(f.dir, "keys", "roots"),
		"-as", "asks@pat", "-key", filepath.Join(f.dir, "keys", "asks.key"), "-task", strings.ToLower(id), "-text", "changed")
}
