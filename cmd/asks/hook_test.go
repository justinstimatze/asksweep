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
