package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func (f *fixture) onAnswer(script string) {
	p := filepath.Join(f.dir, "on-answer")
	os.WriteFile(p, []byte("#!/bin/sh\n"+script+"\n"), 0o755)
	f.env = append(f.env, "ASKS_ON_ANSWER="+p+" "+filepath.Join(f.dir, "heard"))
}

func TestAnAnswerIsHandedToTheOnAnswerCommandAsJSON(t *testing.T) {
	f := newFixture(t)
	f.onAnswer(`echo "$#" > "$1.args"; cat > "$1"`)
	q := `Ship "it"; touch pwned $(touch pwned)?`
	id := idOf(t, f.must("proj1", "add", q, "--why", "the release waits"))
	f.must("proj2", "answer", id, "yes; touch pwned `touch pwned`")
	var got item
	b, _ := os.ReadFile(filepath.Join(f.dir, "heard"))
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatalf("%v: %s", err, b)
	}
	if got.ID != id || got.Project != "proj1" || got.RaisedBy != "asks@pat" || got.Text != q || got.Answer != "yes; touch pwned `touch pwned`" {
		t.Fatalf("the command was given %+v", got)
	}
	if b, _ := os.ReadFile(filepath.Join(f.dir, "heard.args")); strings.TrimSpace(string(b)) != "1" {
		t.Fatalf("the command got %s arguments, want only its own", b)
	}
	if _, err := os.Stat(filepath.Join(f.root, "proj2", "pwned")); err == nil {
		t.Fatal("the item's text reached a shell")
	}
}

func TestAFailingOnAnswerCommandIsShownAndTheAnswerStays(t *testing.T) {
	for name, tc := range map[string]struct{ script, want string }{
		"it exits 1":            {"echo no session >&2; exit 1", "exit status 1: no session"},
		"it outlasts its limit": {"sleep 60 & wait", "stopped after 5s"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.onAnswer(tc.script)
			id := idOf(t, f.must("proj1", "add", "Ship it?", "--why", "the release waits"))
			start := time.Now()
			out := f.must("proj1", "answer", id, "yes")
			if !strings.Contains(out, "ok "+id+" answered: yes") || !strings.Contains(out, "ASKS_ON_ANSWER failed: "+tc.want) {
				t.Fatalf("answer: %s", out)
			}
			if d := time.Since(start); d > 30*time.Second {
				t.Fatalf("the command held the answer up for %s", d)
			}
			if out := f.must("proj1", "show", id); !strings.Contains(out, "answer: yes") || !strings.Contains(out, "· closed") {
				t.Fatalf("the answer did not stay: %s", out)
			}
		})
	}
}

func TestAnAnswerMayStartWithADash(t *testing.T) {
	f := newFixture(t)
	id := idOf(t, f.must("proj1", "add", "What offset?", "--why", "the chart waits"))
	f.must("proj1", "answer", "--", id, "-1 day")
	if out := f.must("proj1", "show", id); !strings.Contains(out, "answer: -1 day") {
		t.Fatalf("show: %s", out)
	}
}
