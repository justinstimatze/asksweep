package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/term"
)

// pty is a real terminal the tests hold the other end of.
type pty struct {
	t           *testing.T
	master, tty *os.File
	mu          sync.Mutex
	out         strings.Builder
}

func ioctl(t *testing.T, f *os.File, req uintptr, p unsafe.Pointer) {
	t.Helper()
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), req, uintptr(p)); e != 0 {
		t.Fatal(e)
	}
}

func newPty(t *testing.T, w, h int) *pty {
	t.Helper()
	m, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skip(err)
	}
	var n, unlock int32
	ioctl(t, m, syscall.TIOCSPTLCK, unsafe.Pointer(&unlock))
	ioctl(t, m, syscall.TIOCGPTN, unsafe.Pointer(&n))
	tty, err := os.OpenFile("/dev/pts/"+strconv.Itoa(int(n)), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	p := &pty{t: t, master: m, tty: tty}
	p.resize(w, h)
	t.Cleanup(func() { tty.Close(); m.Close() })
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := m.Read(buf)
			p.mu.Lock()
			p.out.Write(buf[:n])
			p.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	return p
}

func (p *pty) resize(w, h int) {
	ioctl(p.t, p.tty, syscall.TIOCSWINSZ, unsafe.Pointer(&[4]uint16{uint16(h), uint16(w), 0, 0}))
}

func (p *pty) output() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.out.String()
}

var sgrRe = regexp.MustCompile(`\x1b\[([0-9;]*[mK]|\d+;1H)`)

// frame is the last screen drawn, as text.
func (p *pty) frame() string {
	out := p.output()
	i := strings.LastIndex(out, "\x1b[1;1H")
	if i < 0 {
		return ""
	}
	return sgrRe.ReplaceAllString(regexp.MustCompile(`\x1b\[\d+;1H`).ReplaceAllString(out[i:], "\n"), "")
}

func (p *pty) waitFor(what string) {
	p.t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if strings.Contains(p.frame(), what) {
			return
		}
	}
	p.t.Fatalf("%q was never drawn; the last screen:\n%s", what, p.frame())
}

func (p *pty) send(s string) { _, _ = p.master.WriteString(s) }

func (f *fixture) watch(p *pty) (*exec.Cmd, chan error) {
	f.t.Helper()
	c := exec.Command(asksBin, "watch")
	c.Dir, c.Env = filepath.Join(f.root, "proj1"), append(os.Environ(), f.env...)
	c.Stdin, c.Stdout, c.Stderr = p.tty, p.tty, p.tty
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := c.Start(); err != nil {
		f.t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()
	f.t.Cleanup(func() { _ = c.Process.Kill() })
	return c, done
}

func (p *pty) restored(before *term.State) {
	p.t.Helper()
	after, err := term.GetState(int(p.tty.Fd()))
	if err != nil || *after != *before {
		p.t.Fatalf("the terminal's settings were not restored: %v", err)
	}
	for end := time.Now().Add(2 * time.Second); !strings.Contains(p.output(), leaveScreen); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			p.t.Fatal("the cursor, line wrap and first screen were not restored")
		}
	}
}

func TestTheTerminalIsRestoredWhenTheWatchPanics(t *testing.T) {
	p := newPty(t, 60, 12)
	before, _ := term.GetState(int(p.tty.Fd()))
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("the panic was swallowed")
			}
		}()
		_ = onTerminal(p.tty, p.tty, func() error { panic("boom") })
	}()
	p.restored(before)
}

func TestTheTerminalIsRestoredOnEveryWayOut(t *testing.T) {
	f := newFixture(t)
	for name, leave := range map[string]func(*pty, *exec.Cmd){
		"q":       func(p *pty, _ *exec.Cmd) { p.send("q") },
		"ctrl-c":  func(p *pty, _ *exec.Cmd) { p.send("\x03") },
		"sigterm": func(_ *pty, c *exec.Cmd) { _ = c.Process.Signal(syscall.SIGTERM) },
		"sighup":  func(_ *pty, c *exec.Cmd) { _ = c.Process.Signal(syscall.SIGHUP) },
	} {
		t.Run(name, func(t *testing.T) {
			p := newPty(t, 60, 12)
			before, _ := term.GetState(int(p.tty.Fd()))
			c, done := f.watch(p)
			p.waitFor("Nothing is waiting")
			leave(p, c)
			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("exit: %v", err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("it did not quit")
			}
			p.restored(before)
		})
	}
}

func TestTheWatchAnswersAndSnoozesOnARealTerminal(t *testing.T) {
	f := newFixture(t)
	f.onAnswer(`cat > "$1"`)
	one := idOf(t, f.must("proj1", "add", "Ship it?", "--why", "the release waits", "--due", "2026-12-02"))
	two := idOf(t, f.must("proj2", "add", "Which region?", "--why", "the move waits", "--due", "2026-12-03"))
	three := idOf(t, f.must("proj2", "add", "Rename the module?", "--why", "the tag waits", "--due", "2026-12-04"))
	p := newPty(t, 60, 12)
	_, done := f.watch(p)
	p.waitFor(">12-02 " + one[2:])
	p.resize(30, 4)
	p.waitFor("+1 more")
	p.resize(60, 12)
	p.waitFor(three[2:] + " · Rename")
	p.send(two[2:] + " eu-west\r")
	p.waitFor("answered: eu-west · u undoes")
	if out := f.must("proj1", "show", two); !strings.Contains(out, "· open") {
		t.Fatalf("saved while it could still be undone: %s", out)
	}
	// An ask filed meanwhile sorts first; the answer still goes to two.
	f.must("proj1", "add", "Something more urgent?", "--why", "the pager", "--due", "2026-11-01")
	p.send("r")
	p.waitFor("late ")
	p.send("Gk") // past the done one
	p.waitFor(">12-04 " + three[2:])
	p.send("s3w\r")
	p.waitFor("snoozed until: 2026-12-22")
	p.send("q")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(f.dir, "heard")); !strings.Contains(string(b), `"id": "`+two+`"`) || !strings.Contains(string(b), `"answer": "eu-west"`) {
		t.Fatalf("ASKS_ON_ANSWER was given %s", b)
	}
	if out := f.must("proj1", "show", two); !strings.Contains(out, "answer: eu-west") {
		t.Fatalf("show %s: %s", two, out)
	}
	if out := f.must("proj1", "show", three); !strings.Contains(out, "snoozed until: 2026-12-22") {
		t.Fatalf("show %s: %s", three, out)
	}
	if out := f.must("proj1", "show", one); !strings.Contains(out, "· open") {
		t.Fatalf("show %s: %s", one, out)
	}
}

func TestQuittingWaitsForTheAnswerBeingSaved(t *testing.T) {
	f := newFixture(t)
	id := idOf(t, f.must("proj1", "add", "Ship it?", "--why", "the release waits"))
	p := newPty(t, 60, 12)
	_, done := f.watch(p)
	p.waitFor(id[2:] + " proj1")
	p.send("ayes\r")
	p.waitFor("u undoes")
	p.send("q")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if out := f.must("proj1", "show", id); !strings.Contains(out, "answer: yes") || !strings.Contains(out, "· closed") {
		t.Fatalf("quitting lost the answer: %s", out)
	}
}

// A shell passes the hangup of its terminal on to what it runs, so the watch
// and the tafereel saving for it can each get one, at any moment.
func TestClosingTheTerminalOfAShellSavesTheAnswer(t *testing.T) {
	f := newFixture(t)
	for i, wait := range []time.Duration{0, 0, 100 * time.Millisecond, 400 * time.Millisecond} {
		id := idOf(t, f.must("proj1", "add", "Ship it?", "--why", "the release waits"))
		p := newPty(t, 60, 12)
		c := exec.Command("bash", "--norc", "--noprofile", "-i")
		c.Dir, c.Env = filepath.Join(f.root, "proj1"), append(os.Environ(), f.env...)
		c.Stdin, c.Stdout, c.Stderr = p.tty, p.tty, p.tty
		c.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		p.send(asksBin + " watch\r")
		p.waitFor(id[2:] + " proj1")
		p.send("ayes\r")
		p.waitFor("u undoes")
		if wait > 0 { // close it while the save is running
			p.send("q")
			time.Sleep(wait)
		}
		// The master closes once the read on it returns, so draw once more.
		_ = p.master.Close()
		p.resize(59, 12)
		_ = p.tty.Close()
		_ = c.Wait()
		saved := false
		for end := time.Now().Add(20 * time.Second); !saved && time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
			out := f.must("proj1", "show", id)
			saved = strings.Contains(out, "answer: yes") && strings.Contains(out, "· closed")
		}
		if !saved {
			left, _ := exec.Command("find", f.dir, "-name", "spool.jsonl", "-size", "+0", "-exec", "cat", "{}", "+").Output()
			t.Fatalf("try %d: closing the terminal lost the answer; waiting to be written: %s\n%s", i, left, f.must("proj1", "show", id))
		}
	}
}
