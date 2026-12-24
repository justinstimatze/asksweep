package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestASnoozedAskLeavesTheDefaultViewStaysOpenAndComesBackOnItsDate(t *testing.T) {
	f := newFixture(t)
	id := idOf(t, f.must("proj1", "add", "Rename the module?", "--why", "the tag waits"))
	if out := f.must("proj2", "snooze", id, "jan", "15"); out != "ok "+id+" snoozed until 2027-01-15\n" {
		t.Fatalf("snooze: %s", out)
	}
	if out := f.must("proj1", "list", "--mine"); out != "nothing open\nsnoozed: 1 more · asks list --mine --snoozed\n" {
		t.Fatalf("list --mine does not leave it out and say so: %s", out)
	}
	if out := f.must("proj1", "list", "--mine", "--json"); strings.TrimSpace(out) != "[]" {
		t.Fatalf("list --mine --json: %s", out)
	}
	for _, args := range [][]string{{"list"}, {"list", "--mine", "--snoozed"}} {
		if out := f.must("proj1", args...); !strings.Contains(out, id) || !strings.Contains(out, "snoozed until 2027-01-15") {
			t.Fatalf("asks %v does not show it as snoozed: %s", args, out)
		}
	}
	if out := f.must("proj1", "show", id); !strings.Contains(out, "· open") || !strings.Contains(out, "snoozed until: 2027-01-15") {
		t.Fatalf("show: %s", out)
	}
	if out := f.hook("proj1"); strings.Contains(out, "Rename the module?") || strings.Contains(out, "1 for pat") {
		t.Fatalf("the hook still raises it: %s", out)
	}
	// A second snooze replaces the first, also with an earlier date.
	f.must("proj1", "snooze", id, "3w")
	if out := f.must("proj1", "list"); !strings.Contains(out, "snoozed until 2026-12-22") {
		t.Fatalf("snoozed again: %s", out)
	}
	f.env = append(f.env, "ASKS_TODAY=2026-12-22")
	if out := f.must("proj1", "list", "--mine"); !strings.Contains(out, id) {
		t.Fatalf("not back on its date: %s", out)
	}
	f.env = append(f.env, "ASKS_TODAY=2026-12-01")
	f.must("proj1", "snooze", id, "off")
	if out := f.must("proj1", "list", "--mine"); !strings.Contains(out, id) {
		t.Fatalf("snooze off did not bring it back: %s", out)
	}
	loose := idOf(t, f.must("proj1", "defer", "tidy", "--when", "after the tag", "--days", "5"))
	f.refused("proj1", "is a loose end", "snooze", loose, "3w")
	f.refused("proj1", "not after today", "snooze", id, "2026-12-01")
	f.refused("proj1", "is not a date", "snooze", id, "whenever")
}

func TestTheSweepAppliesNoDefaultWhileAnAskIsSnoozed(t *testing.T) {
	f := newFixture(t)
	id := idOf(t, f.must("proj1", "add", "Keep the banner?", "--why", "the page waits", "--due", "2026-12-05", "--default", "keep it"))
	f.must("proj1", "snooze", id, "2026-12-20")
	for _, day := range []string{"2026-12-10", "2026-12-20"} { // while snoozed, and all of the day it is back
		f.env = append(f.env, "ASKS_TODAY="+day)
		if out := f.must("proj1", "sweep", "--local"); !strings.Contains(out, "0 answered by default") {
			t.Fatalf("%s: the sweep answered a snoozed ask: %s", day, out)
		}
	}
	f.env = append(f.env, "ASKS_TODAY=2026-12-21")
	if out := f.must("proj1", "sweep", "--local"); !strings.Contains(out, "defaulted "+id) {
		t.Fatalf("the default never applies after the snooze: %s", out)
	}
}

// The sweep's checks can take minutes; here the check itself snoozes the ask.
func TestAnAskSnoozedWhileTheSweepRunsKeepsNoDefault(t *testing.T) {
	f := newFixture(t)
	id := idOf(t, f.must("proj1", "add", "Keep the banner?", "--why", "the page waits", "--due", "2026-11-20", "--default", "keep it", "--check", "pr-merged:o/r#1"))
	bin := filepath.Join(f.dir, "bin")
	os.MkdirAll(bin, 0o755)
	os.WriteFile(filepath.Join(bin, "gh"), []byte(fmt.Sprintf("#!/bin/sh\n'%s' snooze %s 3w >/dev/null 2>&1\necho OPEN\n", asksBin, id)), 0o755)
	f.env = append(f.env, "PATH="+bin+":"+os.Getenv("PATH"))
	if out := f.must("proj1", "sweep"); !strings.Contains(out, "0 answered by default") {
		t.Fatalf("the sweep used the list it read before its checks: %s", out)
	}
	if out := f.must("proj1", "show", id); !strings.Contains(out, "snoozed until: 2026-12-22") {
		t.Fatalf("the check did not snooze it, so this test shows nothing: %s", out)
	}
}

func TestASnoozeSpooledWhileTheRemoteIsDownKeepsItsDate(t *testing.T) {
	f := newFixture(t)
	id := idOf(t, f.must("proj1", "add", "Rename the module?", "--why", "the tag waits"))
	remote := run(t, f.clone, nil, "git", "remote", "get-url", "origin")
	run(t, f.clone, nil, "git", "remote", "set-url", "origin", filepath.Join(f.dir, "gone.git"))
	if out := f.must("proj1", "snooze", id, "3w"); !strings.Contains(out, "spooled") {
		t.Fatalf("want spooled, got %s", out)
	}
	run(t, f.clone, nil, "git", "remote", "set-url", "origin", remote)
	f.env = append(f.env, "ASKS_TODAY=2026-12-03")
	f.must("proj1", "doctor")
	if out := f.must("proj1", "show", id); !strings.Contains(out, "snoozed until: 2026-12-22") {
		t.Fatalf("the replay moved the date: %s", out)
	}
}

func TestParseDayReadsTheDatesPeopleType(t *testing.T) {
	now := time.Date(2026, 12, 23, 0, 0, 0, 0, time.Local)
	for in, want := range map[string]string{
		"2027-01-15": "2027-01-15", "jan 15": "2027-01-15", "Jan 15": "2027-01-15", "15 january": "2027-01-15",
		"dec 30": "2026-12-30", "dec 23": "2027-12-23", "jan 15, 2028": "2028-01-15", "3w": "2027-01-13",
		"3 w": "2027-01-13", "2d": "2026-12-25", "2m": "2027-02-23", "tomorrow": "2026-12-24",
	} {
		if got, err := parseDay(in, now); got != want || err != nil {
			t.Errorf("parseDay(%q) = %q, %v; want %s", in, got, err, want)
		}
	}
	for _, in := range []string{"", "later", "2026-12-23", "2026-01-01", "0d", "feb 30", "2027-13-01", "jan", "15"} {
		if got, err := parseDay(in, now); err == nil {
			t.Errorf("parseDay(%q) = %s, want a refusal", in, got)
		}
	}
}
