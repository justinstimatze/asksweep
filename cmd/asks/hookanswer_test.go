package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func (f *fixture) hookAnswer(prompt string, lines ...any) string {
	f.t.Helper()
	path := filepath.Join(f.dir, "transcript.jsonl")
	var b strings.Builder
	for _, l := range lines {
		js, _ := json.Marshal(l)
		b.Write(append(js, '\n'))
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		f.t.Fatal(err)
	}
	in, _ := json.Marshal(map[string]string{"prompt": prompt, "transcript_path": path})
	c := exec.Command(asksBin, "hook-answer")
	c.Env, c.Stdin = append(os.Environ(), f.env...), strings.NewReader(string(in))
	out, err := c.CombinedOutput()
	if err != nil {
		f.t.Fatalf("hook-answer exited %v: %s", err, out)
	}
	return string(out)
}

func reply(text string) any {
	return map[string]any{"type": "assistant", "message": map[string]any{"content": []any{map[string]string{"type": "text", "text": text}}}}
}

func result(text string) any {
	return map[string]any{"type": "user", "message": map[string]any{"content": []any{map[string]string{"type": "tool_result", "content": text}}}}
}

func TestAnAnswerInTheChatIsTiedToItsAsk(t *testing.T) {
	f := newFixture(t)
	filed := f.must("proj1", "add", "Ship it?", "--why", "the release waits")
	id := idOf(t, filed)
	named := reply("Ship it now? (" + id + ")")
	if out := f.hookAnswer("yes", named); !strings.Contains(out, id+" · Ship it?") || !strings.Contains(out, "asks answer") {
		t.Fatalf("an ask the reply ended on: %q", out)
	}
	if out := f.hookAnswer("yes", result(filed), reply("Filed it. Anything else?")); !strings.Contains(out, id) {
		t.Fatalf("an ask filed by this session: %q", out)
	}
	for name, out := range map[string]string{
		"a list it only read":  f.hookAnswer("yes", result(id+" · proj1 · 0d · Ship it?"), reply("Done.")),
		"an older reply":       f.hookAnswer("yes", named, reply("Done.")),
		"a slash command":      f.hookAnswer("/compact", named),
		"a notice":             f.hookAnswer("<task-notification>", named),
		"a missing transcript": f.hookAnswer("yes"),
	} {
		if out != "" {
			t.Errorf("%s: %q", name, out)
		}
	}
	f.must("proj1", "answer", id, "yes")
	if out := f.hookAnswer("yes", named); out != "" {
		t.Fatalf("a closed ask: %q", out)
	}
}

func TestANewSessionIsToldTheAnswersItMissed(t *testing.T) {
	f := newFixture(t)
	id := idOf(t, f.must("proj1", "add", "Ship it?", "--why", "the release waits"))
	if out := f.must("proj1", "hook"); strings.Contains(out, "answered in the last") {
		t.Fatalf("nothing was answered: %s", out)
	}
	f.must("proj2", "answer", id, "yes, \x1b[31mtoday")
	if out := f.must("proj1", "hook"); !strings.Contains(out, id+" · Ship it? → yes, ") {
		t.Fatalf("hook: %s", out)
	}
	if out := f.must("proj2", "hook"); strings.Contains(out, id) {
		t.Fatalf("another project was told: %s", out)
	}
	if out := f.must("proj1", "show", id); strings.ContainsRune(out, 0x1b) {
		t.Fatalf("an escape reached the terminal: %q", out)
	}
}
