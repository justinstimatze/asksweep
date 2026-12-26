package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
)

// answerTail is how much of the end of a transcript hook-answer reads. A
// long session's transcript can pass a gigabyte.
const answerTail = 1 << 20

var (
	askIDRe = regexp.MustCompile(`\bA-[0-9]+\b`)
	filedRe = regexp.MustCompile(`\bok (A-[0-9]+) \([^)\n]*\), asked `)
)

// hookAnswer is the UserPromptSubmit hook. People often answer an ask in the
// chat, where nothing closes it, and later find it still waiting. When the
// person types, it names the open asks that the last reply mentioned or that
// this session filed lately, so the agent records an answer it was just
// given. It blocks nothing, and any error, or a run over budget, makes it
// silent.
func (w *ws) hookAnswer(stdin io.Reader) string {
	ctx, cancel := context.WithTimeout(context.Background(), hookAskBudget)
	defer cancel()
	w.ctx = ctx
	done := make(chan string, 1)
	go func() {
		defer func() {
			if recover() != nil {
				done <- ""
			}
		}()
		done <- w.hookAnswerText(stdin)
	}()
	select {
	case out := <-done:
		return out
	case <-ctx.Done():
		return ""
	}
}

func (w *ws) hookAnswerText(stdin io.Reader) string {
	var in struct {
		Prompt     string `json:"prompt"`
		Transcript string `json:"transcript_path"`
	}
	if json.NewDecoder(stdin).Decode(&in) != nil || in.Transcript == "" {
		return ""
	}
	// Slash commands, shell lines and notices are not the person answering.
	if p := strings.TrimSpace(in.Prompt); p == "" || strings.ContainsAny(p[:1], "/!<") || strings.HasPrefix(p, "[SYSTEM") {
		return ""
	}
	ids := raised(tail(in.Transcript, answerTail))
	if len(ids) == 0 {
		return ""
	}
	tasks, err := w.exportLocalCached()
	if err != nil {
		return ""
	}
	var b strings.Builder
	n := 0
	for _, t := range tasks {
		if id := shortID(t.ID); n < 5 && w.waiting(t) && slices.Contains(ids, id) {
			fmt.Fprintf(&b, "%s · %s\n", id, clip(headlineOf(t.sec("headline"), oneLine(t.sec("spec"))), 120))
			n++
		}
	}
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("Asks from this session that still wait on %s:\n%sIf this message answers one, or shows it is settled, close it now, before acting on it: "+
		"asks answer <id> \"<their words>\", or asks drop <id> \"<why it is moot>\". Otherwise %s finds it waiting after answering it here. If it answers none, continue.\n", w.c.person, b.String(), w.c.person)
}

// tail is the last n bytes of a file, from the start of a line.
func tail(path string, n int64) []byte {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil
	}
	from := max(0, st.Size()-n)
	b, err := io.ReadAll(io.NewSectionReader(f, from, st.Size()-from))
	if err != nil {
		return nil
	}
	if from > 0 {
		_, b, _ = bytes.Cut(b, []byte("\n"))
	}
	return b
}

// raised is the ids of the asks named in the last reply that has text, and
// of those asks add filed anywhere in the lines.
func raised(lines []byte) []string {
	var ids, last []string
	for l := range bytes.SplitSeq(lines, []byte("\n")) {
		if !bytes.Contains(l, []byte("A-")) && !bytes.Contains(l, []byte(`"assistant"`)) {
			continue
		}
		var e struct {
			Type    string `json:"type"`
			Side    bool   `json:"isSidechain"`
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(l, &e) != nil || e.Side {
			continue
		}
		switch e.Type {
		case "assistant":
			var parts []struct{ Type, Text string }
			if json.Unmarshal(e.Message.Content, &parts) != nil {
				continue
			}
			text := ""
			for _, p := range parts {
				text += p.Text + "\n"
			}
			if strings.TrimSpace(text) != "" {
				last = askIDRe.FindAllString(text, -1)
			}
		case "user": // tool results
			for _, m := range filedRe.FindAllSubmatch(e.Message.Content, -1) {
				ids = append(ids, string(m[1]))
			}
		}
	}
	return append(ids, last...)
}
