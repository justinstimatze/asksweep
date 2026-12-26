package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// fakeGH puts a gh on PATH that answers `gh search issues` with search.json
// and `gh api <path>` with the file named after the path, so inbox and the
// gh-replied check run without the network.
type fakeGH struct{ dir string }

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9]`)

func newFakeGH(t *testing.T, f *fixture) *fakeGH {
	t.Helper()
	d := filepath.Join(f.dir, "fakegh")
	os.MkdirAll(filepath.Join(d, "bin"), 0o755)
	script := `#!/bin/sh
d="` + d + `"
if [ "$1" = search ]; then cat "$d/search.json"; exit 0; fi
if [ "$1" = api ]; then
  f="$d/api/$(printf '%s' "$2" | tr -c 'A-Za-z0-9' '_')"
  [ -f "$f" ] && cat "$f" && exit 0
fi
echo "fake gh: no answer for $*" >&2; exit 1
`
	os.WriteFile(filepath.Join(d, "bin", "gh"), []byte(script), 0o755)
	os.MkdirAll(filepath.Join(d, "api"), 0o755)
	f.env = append(f.env, "PATH="+filepath.Join(d, "bin")+":"+os.Getenv("PATH"))
	return &fakeGH{dir: d}
}

func (g *fakeGH) search(json string) {
	os.WriteFile(filepath.Join(g.dir, "search.json"), []byte(json), 0o644)
}

// issue sets what the gh-replied check reads for repo#n: its state, its
// comment count and, when there are comments, who wrote the last one.
func (g *fakeGH) issue(repo, n, state, comments, lastBy string) {
	p := "repos/" + repo + "/issues/" + n
	os.WriteFile(filepath.Join(g.dir, "api", unsafeName.ReplaceAllString(p, "_")), []byte(state+" "+comments+"\n"), 0o644)
	if lastBy != "" {
		c := p + "/comments?per_page=1&page=" + comments
		os.WriteFile(filepath.Join(g.dir, "api", unsafeName.ReplaceAllString(c, "_")), []byte(lastBy+"\n"), 0o644)
	}
}

const inboxSearch = `[
 {"author":{"login":"alice","is_bot":false},"isPullRequest":false,"number":5,"title":"crash on start","url":"https://github.com/o/proj1/issues/5","repository":{"name":"proj1","nameWithOwner":"o/proj1"}},
 {"author":{"login":"bob","is_bot":false},"isPullRequest":true,"number":6,"title":"add Windows","url":"https://github.com/o/elsewhere/pull/6","repository":{"name":"elsewhere","nameWithOwner":"o/elsewhere"}},
 {"author":{"login":"dependabot[bot]","is_bot":true},"isPullRequest":true,"number":7,"title":"Bump x","url":"u","repository":{"name":"proj1","nameWithOwner":"o/proj1"}},
 {"author":{"login":"o","is_bot":false},"isPullRequest":false,"number":8,"title":"my own note","url":"u","repository":{"name":"proj1","nameWithOwner":"o/proj1"}},
 {"author":{"login":"carol","is_bot":false},"isPullRequest":false,"number":9,"title":"answered already","url":"u","repository":{"name":"proj1","nameWithOwner":"o/proj1"}}
]`

func TestInboxFilesEachUnansweredOutsideItemOnceAndTheSweepClosesItOnReply(t *testing.T) {
	f := newFixture(t)
	g := newFakeGH(t, f)
	g.search(inboxSearch)
	g.issue("o/proj1", "5", "open", "0", "")
	g.issue("o/elsewhere", "6", "open", "1", "bob")
	g.issue("o/proj1", "9", "open", "2", "o") // the owner had the last word

	out := f.must("proj1", "inbox", "--owner", "o", "--project", "proj2")
	if !strings.Contains(out, "inbox: 3 from others, 2 filed now, 0 already filed, 0 errors") {
		t.Fatalf("first run: %s", out)
	}
	p1 := f.must("proj1", "list")
	if !strings.Contains(p1, `Reply to alice's issue on proj1: "crash on start" (#5)`) || strings.Contains(p1, "#9") {
		t.Fatalf("proj1 list (repo-named project; #9 answered, #7 bot, #8 owner): %s", p1)
	}
	if p2 := f.must("proj2", "list"); !strings.Contains(p2, `Reply to bob's pull request on elsewhere: "add Windows" (#6)`) {
		t.Fatalf("proj2 list (fallback for a repository with no project): %s", p2)
	}

	if out := f.must("proj1", "inbox", "--owner", "o", "--project", "proj2"); !strings.Contains(out, "0 filed now, 2 already filed") {
		t.Fatalf("second run filed again: %s", out)
	}

	g.issue("o/proj1", "5", "open", "1", "o") // the owner replies
	g.issue("o/elsewhere", "6", "closed", "1", "bob")
	if out := f.must("proj1", "sweep"); !strings.Contains(out, "2 closed by check") {
		t.Fatalf("sweep after the reply: %s", out)
	}
	if out := f.must("proj1", "list"); out != "nothing open\n" {
		t.Fatalf("answered item still open: %s", out)
	}
}

func TestInboxLeavesADroppedItemClosedUntilSomethingNewHappens(t *testing.T) {
	f := newFixture(t)
	g := newFakeGH(t, f)
	hit := func(updated string) string {
		return `[{"author":{"login":"alice"},"number":5,"title":"crash","url":"u","updatedAt":"` + updated + `","repository":{"name":"proj1","nameWithOwner":"o/proj1"}}]`
	}
	g.issue("o/proj1", "5", "open", "0", "")
	g.search(hit("2020-01-01T00:00:00Z"))
	f.must("proj1", "inbox", "--owner", "o")
	f.must("proj1", "drop", "A-1", "not replying")
	if out := f.must("proj1", "inbox", "--owner", "o"); !strings.Contains(out, "0 filed now") {
		t.Fatalf("a dropped item was filed again: %s", out)
	}
	g.search(hit("2099-01-01T00:00:00Z"))
	if out := f.must("proj1", "inbox", "--owner", "o"); !strings.Contains(out, "1 filed now") {
		t.Fatalf("new activity did not bring it back: %s", out)
	}
}

func TestInboxWithoutOwnerIsRefused(t *testing.T) {
	f := newFixture(t)
	f.refused("proj1", "inbox needs --owner", "inbox")
}

func TestGHRepliedIsAValidCheck(t *testing.T) {
	f := newFixture(t)
	f.must("proj1", "defer", "x", "--when", "after the reply", "--check", "gh-replied:o/r#3")
	f.refused("proj1", "gh-replied:<owner/repo>#<n>", "defer", "y", "--when", "after the reply", "--check", "gh-replied:o/r")
}
