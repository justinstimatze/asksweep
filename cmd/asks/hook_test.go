package main

import (
	"io"
	"strings"
	"testing"
)

func TestHookDoesNotWaitForInputThatNeverComes(t *testing.T) {
	r, w := io.Pipe()
	defer w.Close()
	if cwd := hookCwd(r); cwd != "" {
		t.Fatalf("got %q", cwd)
	}
	if cwd := hookCwd(strings.NewReader(`{"cwd":"/src/app"}`)); cwd != "/src/app" {
		t.Fatalf("got %q", cwd)
	}
}

func TestHookOutputCarriesNoEscapeSequences(t *testing.T) {
	f := newFixture(t)
	f.must("proj1", "add", "Ship \x1b]0;pwned\x07\x1b[31mred?", "--why", "w", "--hold")
	out := f.must("proj1", "hook")
	if !strings.Contains(out, "Ship red?") || strings.ContainsRune(out, 0x1b) {
		t.Fatalf("got %q", out)
	}
}
