package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// The hook's cached export is reused only while the clone's refs and the
// roots stay put: a new ref, or a touched root, must change the key.
func TestExportKeyFollowsRefsAndRoots(t *testing.T) {
	dir := t.TempDir()
	clone := filepath.Join(dir, "clone")
	keys := filepath.Join(dir, "keys")
	os.MkdirAll(filepath.Join(keys, "roots"), 0o700)
	os.WriteFile(filepath.Join(keys, "roots", "a.pub"), []byte("x"), 0o600)
	git := func(args ...string) {
		t.Helper()
		c := exec.Command("git", append([]string{"-C", clone}, args...)...)
		c.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	os.MkdirAll(clone, 0o700)
	git("init", "-q")
	git("commit", "-q", "--allow-empty", "-m", "one")
	w := &ws{c: cfg{clone: clone, keys: keys}}

	k1, ok := w.exportKey()
	if !ok {
		t.Fatal("no key for a real clone")
	}
	if k2, _ := w.exportKey(); k2 != k1 {
		t.Fatal("key changed with nothing changed")
	}
	git("commit", "-q", "--allow-empty", "-m", "two")
	k3, _ := w.exportKey()
	if k3 == k1 {
		t.Fatal("a new commit on a ref left the key unchanged")
	}
	os.WriteFile(filepath.Join(keys, "roots", "b.pub"), []byte("y"), 0o600)
	if k4, _ := w.exportKey(); k4 == k3 {
		t.Fatal("a new root left the key unchanged")
	}
	if _, ok := (&ws{c: cfg{clone: filepath.Join(dir, "missing"), keys: keys}}).exportKey(); ok {
		t.Fatal("a missing clone should fall back to an uncached export")
	}
}
