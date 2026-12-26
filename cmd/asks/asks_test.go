package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

var asksBin string

func TestMain(m *testing.M) {
	dir, _ := os.MkdirTemp("", "asks-bin-")
	asksBin = filepath.Join(dir, "asks")
	if out, err := exec.Command("go", "build", "-o", asksBin, ".").CombinedOutput(); err != nil {
		fmt.Println(string(out))
		os.Exit(1)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

type fixture struct {
	t                *testing.T
	dir, root, clone string
	env              []string
}

// tafereelBin is the tafereel binary the tests drive: $ASKS_TAFEREEL, else
// tafereel on PATH. Without one the workspace tests skip.
func tafereelBin(t *testing.T) string {
	t.Helper()
	tf := os.Getenv("ASKS_TAFEREEL")
	if tf == "" {
		tf = "tafereel"
	}
	p, err := exec.LookPath(tf)
	if err != nil {
		t.Skip("no tafereel binary (" + tf + "); go install github.com/justinstimatze/tafereel/cmd/tafereel@latest")
	}
	return p
}

// newFixture builds a throwaway workspace with the real setup scripts: a
// local bare remote, a test person key, and objectives for proj1 only, so
// proj2 files under unsorted. Projects live under ASKS_ROOT, with one group
// directory, "group", that holds projects.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	tf := tafereelBin(t)
	d := t.TempDir()
	f := &fixture{t: t, dir: d, root: filepath.Join(d, "projects"), clone: filepath.Join(d, "clone")}
	for _, p := range []string{"proj1", "proj2"} {
		os.MkdirAll(filepath.Join(f.root, p), 0o755)
	}
	run(t, d, nil, "git", "init", "-q", "--bare", "-b", "main", "remote.git")
	t.Cleanup(func() {
		settle(filepath.Join(d, "remote.git"))
		// A publish that starts after that quiet half second makes the
		// removal fail, so remove here, trying again until it holds.
		for end := time.Now().Add(10 * time.Second); os.RemoveAll(d) != nil && time.Now().Before(end); {
			time.Sleep(100 * time.Millisecond)
		}
	})
	pub := run(t, d, nil, tf, "keygen", "-as", "pat", "-key", filepath.Join(d, "person.key"))
	os.WriteFile(filepath.Join(d, "roots"), []byte("pat "+strings.SplitN(pub, " ", 2)[1]), 0o600)
	setup := []string{"ASKS_REMOTE=" + filepath.Join(d, "remote.git"), "ASKS_CLONE=" + f.clone,
		"ASKS_KEYS=" + filepath.Join(d, "keys"), "PERSON_KEY=" + filepath.Join(d, "person.key"),
		"PERSON_ROOTS=" + filepath.Join(d, "roots"), "PERSON=pat", "TAFEREEL=" + tf}
	scripts, _ := filepath.Abs(filepath.Join("..", "..", "setup"))
	run(t, d, setup, filepath.Join(scripts, "setup-workspace.sh"))
	run(t, d, setup, filepath.Join(scripts, "setup-objectives.sh"), "proj1")
	f.env = []string{"ASKS_TAFEREEL=" + tf, "ASKS_CLONE=" + f.clone, "ASKS_KEYS=" + filepath.Join(d, "keys"),
		"ASKS_PERSON=pat", "ASKS_ROOT=" + f.root, "ASKS_GROUPS=group", "ASKS_STATE=" + filepath.Join(d, "state"), "ASKS_TODAY=2026-12-01",
		"ASKS_CONFIG=" + filepath.Join(d, "config")} // no config file unless a test writes one
	return f
}

// settle waits, up to five seconds, until nothing has written under dir for
// half a second: tafereel publishes lane events in the background, and the
// temp dir cannot be removed while a publish is still writing objects.
func settle(dir string) {
	snapshot := func() string {
		var b strings.Builder
		filepath.Walk(dir, func(p string, fi os.FileInfo, err error) error {
			if err == nil {
				fmt.Fprintf(&b, "%s %d\n", p, fi.ModTime().UnixNano())
			}
			return nil
		})
		return b.String()
	}
	prev := snapshot()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		time.Sleep(500 * time.Millisecond)
		cur := snapshot()
		if cur == prev {
			return
		}
		prev = cur
	}
}

func run(t *testing.T, dir string, env []string, name string, args ...string) string {
	t.Helper()
	c := exec.Command(name, args...)
	c.Dir, c.Env = dir, append(os.Environ(), env...)
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// asks runs the binary from inside project p; it returns the output and
// whether it exited 0.
func (f *fixture) asks(p string, args ...string) (string, bool) {
	c := exec.Command(asksBin, args...)
	c.Dir, c.Env = filepath.Join(f.root, p), append(os.Environ(), f.env...)
	out, err := c.CombinedOutput()
	return string(out), err == nil
}

func (f *fixture) must(p string, args ...string) string {
	f.t.Helper()
	out, ok := f.asks(p, args...)
	if !ok {
		f.t.Fatalf("asks %v failed: %s", args, out)
	}
	return out
}

func (f *fixture) refused(p, want string, args ...string) {
	f.t.Helper()
	out, ok := f.asks(p, args...)
	if ok || !strings.Contains(out, want) {
		f.t.Fatalf("asks %v: want a refusal containing %q, got ok=%v %s", args, want, ok, out)
	}
}

var okID = regexp.MustCompile(`ok ([AL]-[0-9]+)`)

func idOf(t *testing.T, out string) string {
	m := okID.FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("no id in %q", out)
	}
	return m[1]
}

func TestAnAskAnsweredFromAnotherProjectLeavesEveryList(t *testing.T) {
	f := newFixture(t)
	id := idOf(t, f.must("proj1", "add", "Ship the review step?", "--why", "the release waits", "--due", "2026-12-05", "--default", "no change"))
	if out := f.must("proj1", "list"); !strings.Contains(out, id+" · proj1") || !strings.Contains(out, "due 2026-12-05") {
		t.Fatalf("list: %s", out)
	}
	if out := f.must("proj2", "list", "--mine"); !strings.Contains(out, id) {
		t.Fatalf("list --mine from another project: %s", out)
	}
	f.must("proj2", "answer", strings.ToLower(id), "yes")
	if out := f.must("proj1", "list", "--mine"); out != "nothing open\n" {
		t.Fatalf("answered ask still listed: %s", out)
	}
	f.refused("proj1", "already closed", "answer", id, "again")
}

func TestDeferRefusesWhatCouldNeverClose(t *testing.T) {
	f := newFixture(t)
	f.refused("proj1", "must name the event", "defer", "rerun bench", "--when", "later", "--days", "7")
	f.refused("proj1", "--days 3..30 is required", "defer", "rerun bench", "--when", "after PR 3 merges")
	f.refused("proj1", "--days is 3..30", "defer", "rerun bench", "--when", "after PR 3 merges", "--days", "60")
	f.refused("proj1", "pr-merged:<owner/repo>#<n>", "defer", "rerun bench", "--when", "after PR 3 merges", "--check", "pr-merged:3")
	f.refused("proj1", "shell metacharacter", "defer", "x", "--when", "after y", "--check", "file:/tmp/a;rm")
	f.refused("proj1", "no --why", "add", "Which port?")
	out := f.must("proj1", "defer", "rerun bench", "--when", "after PR 3 merges", "--days", "14")
	if !strings.Contains(out, "expires 2026-12-15") {
		t.Fatalf("defer: %s", out)
	}
}

func TestCloseIsScopedToTheProjectItCameFrom(t *testing.T) {
	f := newFixture(t)
	id := idOf(t, f.must("proj2", "defer", "tidy docs", "--when", "after the rename lands", "--days", "5"))
	if out := f.must("proj2", "list"); !strings.Contains(out, id+" · proj2") {
		t.Fatalf("an unsorted project's item is not listed under it: %s", out)
	}
	f.refused("proj1", "belongs to proj2", "done", id)
	f.refused("proj2", "needs a reason", "drop", id)
	f.must("proj1", "drop", id, "superseded by the new docs site", "--project", "proj2")
	if out := f.must("proj2", "list"); out != "nothing open\n" {
		t.Fatalf("dropped item still open: %s", out)
	}
}

func TestOutsideAProjectIsRefused(t *testing.T) {
	f := newFixture(t)
	c := exec.Command(asksBin, "list")
	c.Dir, c.Env = f.dir, append(os.Environ(), f.env...)
	if out, err := c.CombinedOutput(); err == nil || !strings.Contains(string(out), "not inside a project") {
		t.Fatalf("outside a project: %v %s", err, out)
	}
	f.refused("proj1", "holds projects but is not one", "list", "--project", "group")
	f.refused("proj1", "no project directory", "list", "--project", "nowhere")
}

// A repository under a group directory is its own project, and a linked
// worktree of it shares that project with the main checkout.
func TestAWorktreeSharesItsRepositorysProject(t *testing.T) {
	f := newFixture(t)
	repo := filepath.Join(f.root, "group", "app")
	gitRepo(t, repo)
	run(t, repo, nil, "git", "worktree", "add", "-q", filepath.Join(f.root, "group", "moon"))
	id := idOf(t, f.must("group/moon", "add", "Which model?", "--why", "the router waits", "--due", "2026-11-20", "--default", "no change"))
	main := idOf(t, f.must("group/app", "add", "Which region?", "--why", "the move waits", "--default", "no change"))
	if out := f.must("group/app", "list"); !strings.Contains(out, id+" · app/moon") || !strings.Contains(out, "PAST DUE 2026-11-20") || !strings.Contains(out, main+" · app/main") {
		t.Fatalf("the main checkout does not see the worktree's ask, its worktree or its past due date: %s", out)
	}
	// Each checkout lists its own asks; another worktree's shows only once past due.
	if out := f.hook("group/moon"); !strings.Contains(out, id+" [moon]") || strings.Contains(out, main) || !strings.Contains(out, "omitted: 1 more asks") {
		t.Fatalf("moon's hook does not lead with moon's ask: %s", out)
	}
	if out := f.hook("group/app"); strings.Index(out, main) > strings.Index(out, id) || !strings.Contains(out, main) { // moon's is past due, so it shows second
		t.Fatalf("the main checkout's hook does not lead with its own ask: %s", out)
	}
	f.must("group/app", "drop", id, "the router shipped without it")
	f.refused("group", "holds projects but is not one", "list")
}

// With no ASKS_ROOT the project is the repository's directory name, wherever
// it sits, and a repository with one checkout tags no worktree.
func TestWithoutARootTheProjectIsTheRepository(t *testing.T) {
	f := newFixture(t)
	repo := filepath.Join(f.dir, "src", "myapp")
	gitRepo(t, repo)
	env := slices.DeleteFunc(slices.Clone(f.env), func(kv string) bool { return strings.HasPrefix(kv, "ASKS_ROOT=") })
	asks := func(dir string, args ...string) (string, bool) {
		c := exec.Command(asksBin, args...)
		c.Dir, c.Env = dir, append(os.Environ(), env...)
		out, err := c.CombinedOutput()
		return string(out), err == nil
	}
	out, ok := asks(repo, "defer", "write the docs", "--when", "after the API settles", "--days", "7")
	if !ok {
		t.Fatalf("defer: %s", out)
	}
	id := idOf(t, out)
	if out, _ := asks(repo, "list"); !strings.Contains(out, id+" · myapp · ") {
		t.Fatalf("list: %s", out)
	}
	if out, ok := asks(f.dir, "list"); ok || !strings.Contains(out, "not inside a git repository") {
		t.Fatalf("outside git: %v %s", ok, out)
	}
}

func gitRepo(t *testing.T, dir string) {
	t.Helper()
	os.MkdirAll(dir, 0o755)
	run(t, dir, nil, "git", "init", "-q", "-b", "main")
	run(t, dir, nil, "git", "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "x")
}

func TestSweepClosesWhatItsCheckSettled(t *testing.T) {
	f := newFixture(t)
	marker := filepath.Join(f.dir, "landed")
	id := idOf(t, f.must("proj1", "defer", "announce it", "--when", "once the file lands", "--check", "file:"+marker))
	if out := f.must("proj1", "sweep", "--local"); !strings.Contains(out, "0 closed by check") {
		t.Fatalf("sweep before: %s", out)
	}
	os.WriteFile(marker, nil, 0o644)
	if out := f.must("proj1", "sweep", "--local"); !strings.Contains(out, "closed "+id+" by check") {
		t.Fatalf("sweep after: %s", out)
	}
	if out := f.must("proj1", "list"); out != "nothing open\n" {
		t.Fatalf("settled item still open: %s", out)
	}
}

func TestTenWritersGetTenNumbers(t *testing.T) {
	f := newFixture(t)
	var wg sync.WaitGroup
	outs := make([]string, 10)
	oks := make([]bool, 10)
	for i := range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			outs[i], oks[i] = f.asks("proj1", "defer", fmt.Sprintf("job %d", i), "--when", "after the freeze", "--days", "7")
		}()
	}
	wg.Wait()
	seen := map[string]bool{}
	for i := range 10 {
		if !oks[i] {
			t.Fatalf("writer %d failed: %s", i, outs[i])
		}
		seen[idOf(t, outs[i])] = true
	}
	list := f.must("proj1", "list")
	if len(seen) != 10 || strings.Count(list, "\n") != 10 {
		t.Fatalf("want 10 distinct ids and 10 listed, got %v\n%s", seen, list)
	}
}

func TestAWriteWhileTheRemoteIsDownIsSpooledAndReplayed(t *testing.T) {
	f := newFixture(t)
	remote := run(t, f.clone, nil, "git", "remote", "get-url", "origin")
	run(t, f.clone, nil, "git", "remote", "set-url", "origin", filepath.Join(f.dir, "gone.git"))
	if out := f.must("proj1", "defer", "retry me", "--when", "after the outage", "--days", "4"); !strings.HasPrefix(out, "spooled") {
		t.Fatalf("want spooled, got %s", out)
	}
	run(t, f.clone, nil, "git", "remote", "set-url", "origin", remote)
	f.must("proj2", "defer", "second", "--when", "after the outage", "--days", "4")
	list := f.must("proj1", "list", "--all")
	if !strings.Contains(list, "retry me") || !strings.Contains(list, "second") {
		t.Fatalf("spooled write not replayed: %s", list)
	}
	if b, _ := os.ReadFile(filepath.Join(f.dir, "state", "spool.jsonl")); len(b) != 0 {
		t.Fatalf("spool not emptied: %s", b)
	}
}

func TestAWriteBeforeSetupIsRefusedNotSpooled(t *testing.T) {
	f := newFixture(t)
	env := f.env
	f.env = append(slices.Clone(env), "ASKS_CLONE="+filepath.Join(f.dir, "not-set-up"))
	f.refused("proj1", "run setup/setup-workspace.sh", "add", "Postgres or SQLite?", "--why", "the schema waits on it")
	if _, err := os.Stat(filepath.Join(f.dir, "state", "spool.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("a write before setup was spooled: %v", err)
	}
	f.env = env
	if id := idOf(t, f.must("proj1", "add", "Postgres or SQLite?", "--why", "the schema waits on it")); id != "A-1" {
		t.Fatalf("first ask after setup is %s, want A-1", id)
	}
	if list := f.must("proj1", "list"); strings.Count(list, "Postgres or SQLite?") != 1 {
		t.Fatalf("want the ask listed once, got:\n%s", list)
	}
}

// One clone per host is the supported setup. A second clone writing as the
// same identity forks its lane; tafereel's sync refuses with "lane forked"
// and keeps the clone's own events. What the wrapper owes is
// distinct numbers, and that refusal reaching whoever runs asks there.
func TestASecondCloneGetsItsOwnNumberAndIsToldItForked(t *testing.T) {
	f := newFixture(t)
	f.must("proj1", "defer", "first", "--when", "after x", "--days", "4")
	second := filepath.Join(f.dir, "clone2")
	run(t, f.dir, nil, "git", "clone", "-q", filepath.Join(f.dir, "remote.git"), second)
	g := *f
	g.env = append(append([]string{}, f.env...), "ASKS_CLONE="+second)
	a := idOf(t, g.must("proj1", "defer", "from the second clone", "--when", "after x", "--days", "4"))
	b := idOf(t, f.must("proj1", "defer", "third", "--when", "after x", "--days", "4"))
	if a == b || a == "L-1" || b == "L-1" {
		t.Fatalf("numbers reused: second clone %s, first clone %s", a, b)
	}
	f.must("proj1", "doctor")
	g.refused("proj1", "forked", "doctor")
}

// A second machine joins as its own agent, so neither machine's lane forks and
// each sees the other's items.
func TestASecondMachineWithItsOwnAgentSharesTheWorkspace(t *testing.T) {
	f := newFixture(t)
	f.must("proj1", "defer", "first", "--when", "after x", "--days", "4")
	home := filepath.Join(f.dir, "home2")
	os.MkdirAll(home, 0o755)
	tf := tafereelBin(t)
	keys := filepath.Join(home, "keys")
	join := []string{"HOME=" + home, "ASKS_REMOTE=" + filepath.Join(f.dir, "remote.git"), "ASKS_CLONE=" + filepath.Join(home, "clone"),
		"ASKS_KEYS=" + keys, "PERSON=pat", "ROOTS_LINE=" + strings.TrimSpace(run(t, f.dir, nil, "cat", "roots")), "TAFEREEL=" + tf,
		"ASKS_ROOT=" + f.root, "ASKS_CONFIG=" + filepath.Join(home, "config")}
	script, _ := filepath.Abs(filepath.Join("..", "..", "setup", "join-machine.sh"))
	run(t, f.dir, join, script, "box")
	pub, err := os.ReadFile(filepath.Join(keys, "asks-box.pub"))
	if err != nil {
		t.Fatal(err)
	}
	run(t, f.dir, nil, tf, "grant", "-repo", f.clone, "-roots", filepath.Join(f.dir, "roots"), "-as", "pat", "-key", filepath.Join(f.dir, "person.key"),
		"-agent", "asks-box@pat", "-agent-key", strings.TrimSpace(string(pub)), "-roles", "worker,gardener")
	g := *f
	g.env = []string{"HOME=" + home, "ASKS_CONFIG=" + filepath.Join(home, "config"), "ASKS_STATE=" + filepath.Join(home, "state"), "ASKS_TODAY=2026-12-01"}
	a := idOf(t, g.must("proj1", "defer", "from the box", "--when", "after x", "--days", "4"))
	b := idOf(t, f.must("proj1", "defer", "third", "--when", "after x", "--days", "4"))
	if a == b {
		t.Fatalf("both machines filed %s", a)
	}
	f.must("proj1", "doctor")
	g.must("proj1", "doctor")
	if l := g.must("proj1", "list"); !strings.Contains(l, "third") || !strings.Contains(l, "from the box") {
		t.Fatalf("the box does not see both items:\n%s", l)
	}
	// Either machine closes what the other filed.
	g.must("proj1", "done", b, "--note", "closed on the box")
	// Filings publish in the background, so the box's takes a moment to arrive.
	for i := 0; i < 40 && !strings.Contains(f.must("proj1", "list"), "from the box"); i++ {
		f.must("proj1", "doctor") // syncs
		time.Sleep(250 * time.Millisecond)
	}
	f.must("proj1", "done", a, "--note", "closed on the first machine")
}

func (f *fixture) hook(p string) string {
	c := exec.Command(asksBin, "hook")
	c.Env = append(os.Environ(), f.env...)
	c.Stdin = strings.NewReader(`{"cwd":"` + filepath.Join(f.root, p) + `"}`)
	out, err := c.CombinedOutput()
	if err != nil {
		f.t.Fatalf("hook exited %v: %s", err, out)
	}
	return string(out)
}

func TestTheHookShowsOnlyThisProjectAndTellsThePersonOnce(t *testing.T) {
	f := newFixture(t)
	f.must("proj1", "sweep", "--local")
	if out := f.hook("proj1"); out != "" {
		t.Fatalf("nothing open, fresh sweep: want silence, got %q", out)
	}
	a := idOf(t, f.must("proj1", "add", "Which port?", "--why", "the deploy waits", "--default", "no change"))
	for i := range 5 {
		f.must("proj1", "defer", fmt.Sprintf("job %d", i), "--when", "after the freeze", "--days", fmt.Sprint(5+i))
	}
	f.must("proj2", "defer", "elsewhere", "--when", "after the freeze", "--days", "9")
	out := f.hook("proj1")
	for _, want := range []string{"asks for proj1: 1 open for pat, 5 loose ends", a + " · ", "job 0", "omitted: 2 more", "asks: 1 for pat"} {
		if !strings.Contains(out, want) {
			t.Fatalf("hook missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "elsewhere") || strings.Contains(out, "job 4") {
		t.Fatalf("hook shows another project's item or more than 3 loose ends:\n%s", out)
	}
	if out := f.hook("proj2"); strings.Contains(out, "asks: 1 for pat") {
		t.Fatalf("person line repeated with nothing changed:\n%s", out)
	}
	if out := f.hook(".."); out != "" {
		t.Fatalf("outside a project with nothing new: want silence, got %q", out)
	}
	f.env = append(f.env, "ASKS_CLONE="+filepath.Join(f.dir, "missing"))
	if out := f.hook("proj1"); out != "" {
		t.Fatalf("broken workspace: want silence, got %q", out)
	}
}

// A project with many worktrees can hold many asks; a session opens on its
// own worktree's, capped, plus other worktrees' past-due ones, and a count of
// the rest.
func TestTheHookCapsAProjectsAsks(t *testing.T) {
	f := newFixture(t)
	repo := filepath.Join(f.root, "group", "app")
	gitRepo(t, repo)
	run(t, repo, nil, "git", "worktree", "add", "-q", filepath.Join(f.root, "group", "feature"))
	for i := range 12 {
		f.must("group/app", "add", fmt.Sprintf("Main question %d?", i), "--why", "context", "--due", "2026-12-20")
	}
	f.must("group/feature", "add", "Feature question?", "--why", "context", "--due", "2026-12-20")
	f.must("group/feature", "add", "Feature question two?", "--why", "context", "--due", "2026-12-21")
	f.must("group/app", "add", "Overdue hotfix question?", "--why", "context", "--worktree", "hotfix", "--due", "2026-11-25")
	allID := idOf(t, f.must("group/app", "add", "Question for every worktree?", "--why", "every worktree waits", "--worktree", "all", "--default", "no change"))
	out := f.hook("group/feature")
	if !strings.Contains(out, allID+" [all]") {
		t.Fatalf("feature's hook hides the ask for every worktree:\n%s", out)
	}
	if !strings.Contains(out, "Feature question?") || !strings.Contains(out, "Overdue hotfix question?") ||
		strings.Contains(out, "Main question") || !strings.Contains(out, "omitted: 12 more asks · asks list --worktree feature") ||
		strings.Index(out, "Feature question two?") > strings.Index(out, allID) {
		t.Fatalf("feature's hook:\n%s", out)
	}
	if out := f.hook("group/app"); strings.Count(out, "Main question") != 8 || !strings.Contains(out, allID) || !strings.Contains(out, "omitted: 6 more asks") {
		t.Fatalf("the main checkout's hook:\n%s", out)
	}
	if out := f.must("group/feature", "list", "--worktree", "feature"); strings.Count(out, "\n") != 2 {
		t.Fatalf("list --worktree feature:\n%s", out)
	}
}

func TestEveryAskGetsADueDateAndNeedsNoDefault(t *testing.T) {
	for _, tc := range []struct {
		name    string
		args    []string
		refuse  string // a refusal containing this, or "" when the add succeeds
		wantDue string
	}{
		{"no default is filed", []string{"add", "Which port?", "--why", "the deploy waits"}, "", "due 2026-12-08"},
		{"no why is refused", []string{"add", "Which port?", "--default", "8080"}, "no --why", ""},
		{"no due date means seven days out", []string{"add", "Which port?", "--why", "the deploy waits", "--default", "8080"}, "", "due 2026-12-08"},
		{"an explicit due date wins", []string{"add", "Which port?", "--why", "the deploy waits", "--default", "8080", "--due", "2026-12-03"}, "", "due 2026-12-03"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			if tc.refuse != "" {
				f.refused("proj1", tc.refuse, tc.args...)
				if out := f.must("proj1", "list"); !strings.Contains(out, "nothing open") {
					t.Fatalf("a refused add filed something: %s", out)
				}
				return
			}
			f.must("proj1", tc.args...)
			if out := f.must("proj1", "list"); !strings.Contains(out, tc.wantDue) {
				t.Fatalf("want %q in the list: %s", tc.wantDue, out)
			}
		})
	}
}

func TestSweepAppliesTheDefaultOnlyToAnAskPastDueWithOne(t *testing.T) {
	for _, tc := range []struct {
		name     string
		add      []string
		applied  bool
		wantOpen bool
	}{
		{"past due with a default is answered", []string{"--due", "2026-11-20", "--default", "use 8080"}, true, false},
		{"not yet due is left", []string{"--due", "2026-12-05", "--default", "use 8080"}, false, true},
		{"due today is left", []string{"--due", "2026-12-01", "--default", "use 8080"}, false, true},
		{"past due but held is left", []string{"--due", "2026-11-20", "--default", "use 8080", "--hold"}, false, true},
		{"past due with no default is left", []string{"--due", "2026-11-20"}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			id := idOf(t, f.must("proj1", append([]string{"add", "Which port?", "--why", "the deploy waits"}, tc.add...)...))
			out := f.must("proj1", "sweep", "--local")
			if got := strings.Contains(out, "defaulted "+id); got != tc.applied {
				t.Fatalf("applied=%v, want %v: %s", got, tc.applied, out)
			}
			open := strings.Contains(f.must("proj1", "list", "--all"), id+" · ")
			if open != tc.wantOpen {
				t.Fatalf("open=%v, want %v: %s", open, tc.wantOpen, out)
			}
			if tc.applied {
				got := f.must("proj1", "list", "--defaulted")
				if !strings.Contains(got, id) || !strings.Contains(got, "DEFAULTED use 8080") {
					t.Fatalf("list --defaulted does not show the applied default: %s", got)
				}
				if _, ok := f.asks("proj1", "answer", id, "again"); ok {
					t.Fatal("a defaulted ask was still open to answer")
				}
			}
		})
	}
}

func TestListMineDefaultedShowsDefaultedAsksFromEveryProject(t *testing.T) {
	f := newFixture(t)
	id := idOf(t, f.must("proj1", "add", "Which port?", "--why", "the deploy waits", "--due", "2026-11-20", "--default", "use 8080"))
	f.must("proj1", "sweep", "--local")
	if got := f.must("proj2", "list", "--mine", "--defaulted"); !strings.Contains(got, id) {
		t.Fatalf("list --mine --defaulted from another project does not show %s: %s", id, got)
	}
}

func TestAHeldAskPastDueShowsAsOverdueAtTheTopAndStaysOpen(t *testing.T) {
	f := newFixture(t)
	other := idOf(t, f.must("proj1", "add", "Older plain ask?", "--why", "x", "--default", "y", "--due", "2026-11-01"))
	held := idOf(t, f.must("proj1", "add", "Spend 500 on the license?", "--why", "the purchase waits", "--default", "no", "--due", "2026-11-25", "--hold"))
	soon := idOf(t, f.must("proj1", "add", "Held but not due?", "--why", "x", "--default", "no", "--due", "2026-12-20", "--hold"))
	list := f.must("proj1", "list")
	if !strings.Contains(list, held+" · proj1 · ") || !strings.Contains(list, "OVERDUE (held for pat) 2026-11-25") {
		t.Fatalf("a held ask past due is not marked overdue: %s", list)
	}
	if strings.Index(list, held) > strings.Index(list, other) {
		t.Fatalf("the overdue held ask is not first: %s", list)
	}
	if strings.Contains(strings.SplitN(list, soon, 2)[1], "OVERDUE") {
		t.Fatalf("a held ask not yet due shows as overdue: %s", list)
	}
	f.must("proj1", "sweep", "--local")
	if after := f.must("proj1", "list"); !strings.Contains(after, held) || !strings.Contains(after, soon) || strings.Contains(after, other) {
		t.Fatalf("sweep should apply only the plain default: %s", after)
	}
	if out := f.hook("proj1"); !strings.Contains(out, "OVERDUE (held for pat)") {
		t.Fatalf("the SessionStart hook does not show the overdue held ask: %s", out)
	}
}

// An ask filed with --task names the task in another workspace it blocks:
// its answer, or the default the sweep applies, is posted there as a
// comment, which is what brings a task given back for a person's answer
// back to the agents. A workspace the links file lacks is refused at add.
func TestAnAnswerIsPostedOnTheTaskItBlocks(t *testing.T) {
	f := newFixture(t)
	tf := tafereelBin(t)
	links := filepath.Join(f.dir, "links")
	os.WriteFile(links, []byte("work "+f.clone+" asks@pat "+filepath.Join(f.dir, "keys", "asks.key")+" "+filepath.Join(f.dir, "keys", "roots")+"\n"), 0o600)
	f.env = append(f.env, "ASKS_LINKS="+links)
	for _, id := range []string{"blocked", "blocked-too", "blocked-later"} {
		run(t, f.dir, nil, tf, "file", "-repo", f.clone, "-as", "asks@pat", "-key", filepath.Join(f.dir, "keys", "asks.key"), "-roots", filepath.Join(f.dir, "keys", "roots"),
			"-task", id, "-objective", "proj1", "-section", "spec=Waits on the owner")
	}
	f.refused("proj1", "no workspace", "add", "Which port?", "--why", "w", "--default", "d", "--task", "elsewhere:blocked")
	f.refused("proj1", "WORKSPACE:ID", "add", "Which port?", "--why", "w", "--default", "d", "--task", "work")
	id := idOf(t, f.must("proj1", "add", "Which port?", "--why", "the deploy waits", "--default", "use 8080", "--task", "work:blocked"))
	if out := f.must("proj1", "answer", id, "use 9090"); !strings.Contains("\n"+out, "\nposted to work:blocked\n") {
		t.Fatalf("answer: %s", out)
	}
	late := idOf(t, f.must("proj1", "add", "Which region?", "--why", "the deploy waits", "--default", "eu-west-3", "--due", "2026-11-20", "--task", "work:blocked-too"))
	if out := f.must("proj1", "sweep", "--local"); !strings.Contains("\n"+out, "\nposted to work:blocked-too\n") {
		t.Fatalf("sweep: %s", out)
	}
	// An ask filed without --task is linked afterwards, once.
	later := idOf(t, f.must("proj1", "add", "Which zone?", "--why", "the deploy waits", "--default", "a"))
	f.refused("proj1", "no workspace", "link", later, "elsewhere:blocked-later")
	f.must("proj1", "link", later, "work:blocked-later")
	f.refused("proj1", "already linked", "link", later, "work:blocked")
	if out := f.must("proj1", "answer", later, "zone b"); !strings.Contains("\n"+out, "\nposted to work:blocked-later\n") {
		t.Fatalf("answer after link: %s", out)
	}
	for task, want := range map[string]string{"blocked": "use 9090", "blocked-too": "default applies: eu-west-3", "blocked-later": "zone b"} {
		out := run(t, f.dir, nil, tf, "export", "-repo", f.clone, "-as", "pat", "-key", filepath.Join(f.dir, "person.key"), "-roots", filepath.Join(f.dir, "roots"), "-local", "-task", task)
		if !strings.Contains(out, want) || !strings.Contains(out, `"by":"asks@pat"`) {
			t.Fatalf("%s has no comment from asks@pat with %q (%s, %s):\n%s", task, want, id, late, out)
		}
	}
}

// The config file gives cron, hooks and shells the same settings; the
// environment overrides it, and a line that is not a setting is named and
// skipped rather than taken.
func TestTheConfigFileSetsWhatTheEnvironmentLeavesUnset(t *testing.T) {
	f := newFixture(t)
	env := slices.DeleteFunc(slices.Clone(f.env), func(kv string) bool {
		return strings.HasPrefix(kv, "ASKS_PERSON=") || strings.HasPrefix(kv, "ASKS_STATE=")
	})
	os.WriteFile(filepath.Join(f.dir, "config"), []byte("# settings\nASKS_PERSON = robin\nASKS_STATE=~/asks-state\nASKS_COLOUR=blue\n"), 0o600)
	asks := func(extra ...string) string {
		c := exec.Command(asksBin, "-h")
		c.Dir, c.Env = filepath.Join(f.root, "proj1"), append(append(os.Environ(), env...), extra...)
		out, _ := c.CombinedOutput()
		return string(out)
	}
	if out := asks(); !strings.Contains(out, "asks: questions for robin") {
		t.Fatalf("the config file's person is not used:\n%s", out)
	}
	if out := asks("ASKS_PERSON=sam"); !strings.Contains(out, "asks: questions for sam") {
		t.Fatalf("the environment does not override the config file:\n%s", out)
	}
	// -h never reads the state directory, so check the ~/ expansion and the
	// unknown key through the parser itself.
	m := readConfigFile(filepath.Join(f.dir, "config"), "/home/robin")
	if m["ASKS_STATE"] != "/home/robin/asks-state" {
		t.Fatalf("~/ is not expanded: %q", m["ASKS_STATE"])
	}
	if _, ok := m["ASKS_COLOUR"]; ok {
		t.Fatal("a key that is not a setting was taken")
	}
	if out := asks(); !strings.Contains(out, "line 4: not a setting") {
		t.Fatalf("the unknown key is not named:\n%s", out)
	}
}

// A session that did not raise an ask can read all of it back, from another
// project and from outside any.
func TestShowAndFullListPrintAnAskWhole(t *testing.T) {
	f := newFixture(t)
	q := "Which database? " + strings.Repeat("a long reason ", 20) + "Options: Postgres <or> SQLite."
	why := strings.Repeat("the schema waits ", 20) + "END-WHY"
	id := idOf(t, f.must("proj1", "add", q, "--why", why, "--default", "SQLite", "--due", "2026-11-25", "--hold",
		"--worktree", "moon", "--check", "file:/nonexistent/x"))
	other := idOf(t, f.must("proj2", "add", "Second?", "--why", "y"))
	loose := idOf(t, f.must("proj1", "defer", "rerun bench", "--when", "after PR 3 merges", "--days", "14"))
	whole := []string{id + " · proj1/moon · open · OVERDUE (held for pat) 2026-11-25", q, "why: " + why,
		"default: SQLite", "due: 2026-11-25", "hold: yes", "check: file:/nonexistent/x", "by asks@pat"}

	c := exec.Command(asksBin, "show", strings.ToLower(id))
	c.Dir, c.Env = f.dir, append(os.Environ(), f.env...)
	shown, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("show outside a project: %v %s", err, shown)
	}
	full := f.must("proj2", "list", "--mine", "--full")
	for _, want := range whole {
		if !strings.Contains(string(shown), want) {
			t.Errorf("show lacks %q: %s", want, shown)
		}
		if !strings.Contains(full, want) {
			t.Errorf("list --mine --full lacks %q: %s", want, full)
		}
	}
	if !strings.Contains(full, other) || strings.Contains(full, loose) {
		t.Errorf("list --mine --full should hold both asks and no loose end: %s", full)
	}

	var items []item
	out := f.must("proj2", "list", "--mine", "--json")
	if err := json.Unmarshal([]byte(out), &items); err != nil || len(items) != 2 {
		t.Fatalf("list --mine --json: %v, %d items: %s", err, len(items), out)
	}
	if it := items[0]; it.ID != id || it.Text != q || it.Why != why || !it.Hold || !it.PastDue || it.Worktree != "moon" {
		t.Errorf("list --mine --json first item: %+v", it)
	}
	if out := f.must("proj1", "show", loose); !strings.Contains(out, "when: after PR 3 merges") || !strings.Contains(out, "expires: ") {
		t.Errorf("show of a loose end: %s", out)
	}

	f.must("proj1", "drop", loose, "the bench is gone")
	if out := f.must("proj1", "show", loose); !strings.Contains(out, "dropped: the bench is gone") || strings.Contains(out, "expires: ") {
		t.Errorf("show of a dropped loose end: %s", out)
	}
	f.must("proj1", "answer", id, "Postgres")
	if out := f.must("proj1", "show", id); !strings.Contains(out, " · closed\n") || !strings.Contains(out, "answer: Postgres") {
		t.Errorf("show of an answered ask: %s", out)
	}
	f.refused("proj1", "no item A-999", "show", "A-999")
	f.refused("proj1", "not both", "list", "--full", "--json")
	if out := f.must("proj2", "list", "--mine", "--json", "--worktree", "nowhere"); out != "[]\n" {
		t.Errorf("an empty --json list is not an empty array: %q", out)
	}
}

func TestShowPrintsTheLinkedTaskAndComments(t *testing.T) {
	w := &ws{c: cfg{person: "pat", today: time.Date(2026, 12, 1, 0, 0, 0, 0, time.Local)}}
	out := w.text(task{ID: "a-1", Status: "open", Lists: map[string][]string{"labels": {"blocks:acme:ENG-12"}},
		FiledBy: "asks@pat", LastAt: 1796511807, Sections: []section{{Name: "since", Text: "2026-10-02", At: 1796511807}},
		Comments: []comment{{By: "bo@pat", At: 1796511807, Text: "see the PR"}}})
	if !strings.Contains(out, "task: acme:ENG-12\n") || !strings.Contains(out, "bo@pat: see the PR\n") || !strings.Contains(out, "raised: 2026-10-02 by asks@pat\n") {
		t.Fatal(out)
	}
}

// An imported item's age counts from the date it was first raised, not from
// its import; a since that is no date is ignored.
func TestAnImportedItemsAgeCountsFromItsFirstDate(t *testing.T) {
	today := time.Date(2026, 12, 1, 0, 0, 0, 0, time.Local)
	imported := today.AddDate(0, 0, -2).Unix()
	w := &ws{c: cfg{person: "pat", today: today}}
	for since, want := range map[string]int{"2026-11-21": 10, "": 2, "last month": 2} {
		it := task{LastAt: imported, Sections: []section{{Name: "since", Text: since, At: imported}}}
		if got := w.ageDays(it); got != want {
			t.Errorf("since %q: %d days old, want %d", since, got, want)
		}
	}
}

func TestDoneIsRefusedOnAnAskAndKeptForALooseEnd(t *testing.T) {
	f := newFixture(t)
	ask := idOf(t, f.must("proj1", "add", "Rotate the staging key?", "--why", "the deploy waits"))
	f.refused("proj1", "asks answer "+ask, "done", ask)
	f.refused("proj1", "asks answer "+ask, "done", strings.ToLower(ask))
	end := idOf(t, f.must("proj1", "defer", "tidy docs", "--when", "after the rename lands", "--days", "5"))
	if out := f.must("proj1", "done", end); !strings.Contains(out, "ok "+end+" done") {
		t.Fatalf("done on a loose end: %s", out)
	}
	if out := f.must("proj1", "list"); !strings.Contains(out, ask) || strings.Contains(out, end) {
		t.Fatalf("the refused ask closed or the loose end stayed open: %s", out)
	}
}

func TestSearchFindsAClosedAskByItsWordsAndPrintsItsAnswer(t *testing.T) {
	f := newFixture(t)
	id := idOf(t, f.must("proj1", "add", "Give the deploy bot its review key?", "--why", "the review check waits on REVIEW_KEY_TOKEN"))
	other := idOf(t, f.must("proj2", "add", "Which region for the bucket?", "--why", "the move waits"))
	f.must("proj2", "answer", id, "yes, from the shared secrets project")
	out := f.must("proj2", "search", "review key deploy bot")
	if !strings.Contains(out, id+" · proj1 · closed") || !strings.Contains(out, "answer: yes, from the shared secrets project") || strings.Contains(out, other) {
		t.Fatalf("search did not print the closed ask with its answer, or printed an unrelated one: %s", out)
	}
	if out := f.must("proj1", "search", "bucket region"); !strings.Contains(out, other+" · proj2 · open") {
		t.Fatalf("search did not find an open ask in another project: %s", out)
	}
	if out := f.must("proj1", "search", "lighthouse zebra"); out != "no match\n" {
		t.Fatalf("search matched words no item holds: %s", out)
	}
	// Filing the same question again prints the closed one and its answer first, then files.
	again := f.must("proj1", "add", "Should the deploy bot get the review key?", "--why", "the review check waits")
	if !strings.Contains(again, "asked before?") || !strings.Contains(again, id) || !strings.Contains(again, "answer: yes, from the shared secrets project") || idOf(t, again) == id {
		t.Fatalf("add did not show the earlier answer before filing: %s", again)
	}
	// An add spooled while the remote is down still prints the earlier answer.
	remote := run(t, f.clone, nil, "git", "remote", "get-url", "origin")
	run(t, f.clone, nil, "git", "remote", "set-url", "origin", filepath.Join(f.dir, "gone.git"))
	spooled := f.must("proj1", "add", "Does the deploy bot have its review key yet?", "--why", "the review check waits")
	if !strings.Contains(spooled, "spooled") || !strings.Contains(spooled, "asked before?") || !strings.Contains(spooled, "answer: yes, from the shared secrets project") {
		t.Fatalf("a spooled add did not show the earlier answer: %s", spooled)
	}
	run(t, f.clone, nil, "git", "remote", "set-url", "origin", remote)
	if fresh := f.must("proj1", "add", "Paint the lighthouse banner blue?", "--why", "the page waits"); strings.Contains(fresh, "asked before?") {
		t.Fatalf("add showed a prior match for a new question: %s", fresh)
	}
}

func TestSearchStopsAtItsLimitAndSaysHowManyItLeftOut(t *testing.T) {
	f := newFixture(t)
	for _, q := range []string{"Archive the harbor ledger before March?", "Who signs the harbor ledger for the audit?", "Scan the harbor ledger pages into the drive?"} {
		f.must("proj1", "add", q, "--why", "the audit waits")
	}
	out := f.must("proj1", "search", "harbor ledger", "--limit", "1")
	if strings.Count(out, " · proj1 · open") != 1 || !strings.HasSuffix(out, "omitted: 2 more\n") {
		t.Fatalf("search --limit 1 did not print one match and an omitted line for the other two: %s", out)
	}
	if out := f.must("proj1", "search", "harbor ledger"); strings.Count(out, " · proj1 · open") != 3 || strings.Contains(out, "omitted") {
		t.Fatalf("search under its limit left a match out: %s", out)
	}
}

func TestSearchRefusesALimitUnderOne(t *testing.T) {
	f := newFixture(t)
	f.must("proj1", "add", "Archive the harbor ledger before March?", "--why", "the audit waits")
	for _, n := range []string{"0", "-1"} {
		f.refused("proj1", "--limit is "+n, "search", "harbor ledger", "--limit="+n)
	}
}

// Two shared words are not enough when they carry under half the query's weight.
func TestSearchLeavesOutAnItemHoldingUnderHalfTheQuerysWeight(t *testing.T) {
	items := []task{{ID: "a-1", Title: "harbor ledger"}, {ID: "a-2", Title: "harbor ledger audit scan pages"}}
	got := search(items, "harbor ledger audit scan pages drive")
	if len(got) != 1 || got[0].t.ID != "a-2" {
		t.Fatalf("search returned %v, want only a-2", got)
	}
}

// One rare word can carry over half the query's weight; it is still one word.
func TestSearchNeedsTwoOfAQuerysWords(t *testing.T) {
	items := []task{{ID: "a-1", Title: "lighthouse paint"}}
	for i := range 9 {
		items = append(items, task{ID: fmt.Sprintf("a-%d", i+2), Title: "keyring"})
	}
	if got := search(items, "lighthouse keyring"); len(got) != 0 {
		t.Fatalf("search matched on one word of two: %v", got)
	}
	if got := search(items, "lighthouse"); len(got) != 1 || got[0].t.ID != "a-1" {
		t.Fatalf("a one-word query returned %v, want a-1", got)
	}
}

// An ask closed with no answer settles nothing: search shows it, with the
// close note, but neither add nor the hook offers it as an answer.
func TestADroppedAskShowsInSearchButNotAsAPriorAnswer(t *testing.T) {
	f := newFixture(t)
	id := idOf(t, f.must("proj1", "add", "Rotate the lighthouse keyring this week?", "--why", "the audit waits"))
	f.must("proj1", "drop", id, "the audit moved to next year")
	f.must("proj1", "sweep", "--local")
	if out := f.must("proj1", "search", "rotate lighthouse keyring"); !strings.Contains(out, id) || !strings.Contains(out, "with no answer recorded") || !strings.Contains(out, "the audit moved to next year") {
		t.Fatalf("search did not show the dropped ask with its close note: %s", out)
	}
	if out := f.hookAsk("proj1", "Should we rotate the lighthouse keyring?"); out != "" {
		t.Fatalf("hook-ask offered a dropped ask as an answer: %s", out)
	}
	if out := f.must("proj1", "add", "Rotate the lighthouse keyring next week?", "--why", "the audit waits"); strings.Contains(out, "asked before?") {
		t.Fatalf("add offered a dropped ask as an answer: %s", out)
	}
}

// hookAsk runs hook-ask as a session in project p asking question.
func (f *fixture) hookAsk(p, question string) string {
	in, _ := json.Marshal(map[string]any{"tool_name": "AskUserQuestion", "cwd": filepath.Join(f.root, p),
		"tool_input": map[string]any{"questions": []map[string]any{{"question": question, "header": "Q", "options": []map[string]string{{"label": "Yes"}, {"label": "No"}}}}}})
	return f.hookAskRaw(string(in))
}

func (f *fixture) hookAskRaw(stdin string) string {
	c := exec.Command(asksBin, "hook-ask")
	c.Env = append(os.Environ(), f.env...)
	c.Stdin = strings.NewReader(stdin)
	out, err := c.CombinedOutput()
	if err != nil {
		f.t.Fatalf("hook-ask exited %v: %s", err, out)
	}
	return string(out)
}

func TestTheAskHookInjectsAClosedMatchAndStaysSilentOnANewQuestion(t *testing.T) {
	f := newFixture(t)
	id := idOf(t, f.must("proj1", "add", "Make code review a required check on the deploy bot main branch?", "--why", "merges skip it today"))
	f.must("proj1", "answer", id, "yes, require it")
	f.must("proj1", "sweep", "--local") // the hook reads the local clone
	var got struct {
		H struct {
			Event   string `json:"hookEventName"`
			Context string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	out := f.hookAsk("proj1", "Should code review be required on the deploy bot's main branch?")
	if err := json.Unmarshal([]byte(out), &got); err != nil || got.H.Event != "PreToolUse" ||
		!strings.Contains(got.H.Context, id) || !strings.Contains(got.H.Context, "answer: yes, require it") ||
		!strings.HasSuffix(strings.TrimSpace(got.H.Context), "If this is a new question, continue.") {
		t.Fatalf("hook-ask did not inject the closed match: %v %s", err, out)
	}
	if out := f.hookAsk("proj1", "Which color should the lighthouse banner use?"); out != "" {
		t.Fatalf("hook-ask spoke on a new question: %s", out)
	}
	// Another project's answers are its own business.
	if out := f.hookAsk("proj2", "Should code review be required on the deploy bot's main branch?"); out != "" {
		t.Fatalf("hook-ask showed another project's answer: %s", out)
	}
}

func TestTheAskHookIsSilentAndExitsZeroOnInputItCannotRead(t *testing.T) {
	f := newFixture(t)
	for _, in := range []string{"", "not json", `{"tool_input":{"questions":"no"}}`, `{"cwd":"/","tool_input":{"questions":[{"question":"Rotate the keyring?"}]}}`} {
		if out := f.hookAskRaw(in); out != "" {
			t.Fatalf("hook-ask spoke on %q: %s", in, out)
		}
	}
}

type panicReader struct{}

func (panicReader) Read([]byte) (int, error) { panic("read failed") }

func TestTheAskHookTurnsAPanicIntoSilence(t *testing.T) {
	if out := (&ws{}).hookAsk(panicReader{}); out != "" {
		t.Fatalf("hook-ask returned %q after a panic", out)
	}
}

// A cache miss runs a local export, which can take seconds; the hook gives
// up within its budget rather than hold the question.
func TestTheAskHookGivesUpWhenTheExportOutlastsItsBudget(t *testing.T) {
	d := t.TempDir()
	slow := filepath.Join(d, "tafereel")
	os.WriteFile(slow, []byte("#!/bin/sh\nexec sleep 10\n"), 0o755)
	clone := filepath.Join(d, "clone")
	run(t, d, nil, "git", "init", "-q", clone)
	proj := filepath.Join(d, "projects", "proj1")
	os.MkdirAll(proj, 0o755)
	in, _ := json.Marshal(map[string]any{"cwd": proj, "tool_input": map[string]any{"questions": []map[string]any{{"question": "Rotate the keyring?"}}}})
	c := exec.Command(asksBin, "hook-ask")
	c.Env = append(os.Environ(), "ASKS_TAFEREEL="+slow, "ASKS_CLONE="+clone, "ASKS_KEYS="+filepath.Join(d, "keys"),
		"ASKS_PERSON=pat", "ASKS_ROOT="+filepath.Join(d, "projects"), "ASKS_STATE="+filepath.Join(d, "state"), "ASKS_CONFIG="+filepath.Join(d, "config"))
	c.Stdin = strings.NewReader(string(in))
	start := time.Now()
	out, err := c.CombinedOutput()
	if took := time.Since(start); err != nil || len(out) != 0 || took > hookAskBudget+2*time.Second {
		t.Fatalf("hook-ask on a slow export: err %v, took %v, output %q", err, took, out)
	}
}

// The budget covers the hook's git calls too, not only the export.
func TestTheAskHookGivesUpWhenGitOutlastsItsBudget(t *testing.T) {
	d := t.TempDir()
	bin := filepath.Join(d, "bin")
	os.MkdirAll(bin, 0o755)
	os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\nexec sleep 10\n"), 0o755)
	in, _ := json.Marshal(map[string]any{"cwd": d, "tool_input": map[string]any{"questions": []map[string]any{{"question": "Rotate the keyring?"}}}})
	c := exec.Command(asksBin, "hook-ask")
	c.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "ASKS_CLONE="+filepath.Join(d, "clone"), "ASKS_KEYS="+filepath.Join(d, "keys"),
		"ASKS_PERSON=pat", "ASKS_ROOT="+filepath.Join(d, "projects"), "ASKS_STATE="+filepath.Join(d, "state"), "ASKS_CONFIG="+filepath.Join(d, "config"))
	c.Stdin = strings.NewReader(string(in))
	start := time.Now()
	out, err := c.CombinedOutput()
	if took := time.Since(start); err != nil || len(out) != 0 || took > hookAskBudget+2*time.Second {
		t.Fatalf("hook-ask on a slow git: err %v, took %v, output %q", err, took, out)
	}
}

// A done on an ask spooled before done refused asks is refused on replay:
// it moves to spool.rejected and is not retried.
func TestASpooledDoneOnAnAskIsRejectedOnReplayNotRetried(t *testing.T) {
	f := newFixture(t)
	id := idOf(t, f.must("proj1", "add", "Rotate the keyring?", "--why", "the audit waits"))
	state := filepath.Join(f.dir, "state")
	os.MkdirAll(state, 0o700)
	line, _ := json.Marshal(spooled{"done", []string{id}, "proj1", time.Now().Unix()})
	os.WriteFile(filepath.Join(state, "spool.jsonl"), append(line, '\n'), 0o600)
	f.must("proj1", "sweep", "--local") // replays the spool
	if b, _ := os.ReadFile(filepath.Join(state, "spool.jsonl")); len(b) != 0 {
		t.Fatalf("the refused done stayed in the spool: %s", b)
	}
	if b, _ := os.ReadFile(filepath.Join(state, "spool.rejected")); !strings.Contains(string(b), "done would close it with no answer") {
		t.Fatalf("the refused done was not kept in spool.rejected: %s", b)
	}
	if out := f.must("proj1", "list"); !strings.Contains(out, id) {
		t.Fatalf("the replayed done closed the ask: %s", out)
	}
}

// The sweep stores the default it took as an answer; neither search nor the
// hook may show it as the person's.
func TestADefaultTheSweepTookIsNotShownAsThePersonsAnswer(t *testing.T) {
	f := newFixture(t)
	id := idOf(t, f.must("proj1", "add", "Rotate the lighthouse keyring?", "--why", "the audit waits", "--due", "2026-11-20", "--default", "leave it alone"))
	f.must("proj1", "sweep")
	f.must("proj1", "sweep", "--local")
	for name, out := range map[string]string{"search": f.must("proj1", "search", "rotate lighthouse keyring"),
		"hook-ask": f.hookAsk("proj1", "Should we rotate the lighthouse keyring?")} {
		if !strings.Contains(out, id) || !strings.Contains(out, "default taken, nobody answered: leave it alone") || strings.Contains(out, "answer: leave") {
			t.Fatalf("%s did not say the default was taken with no answer: %s", name, out)
		}
	}
}

func TestAnAnswerAboutOneNumberIsNotOfferedForAnother(t *testing.T) {
	f := newFixture(t)
	id := idOf(t, f.must("proj1", "add", "Merge PR 40?", "--why", "the release waits"))
	f.must("proj1", "answer", id, "yes")
	f.must("proj1", "sweep", "--local")
	if out := f.hookAsk("proj1", "Should we merge PR 41?"); out != "" {
		t.Fatalf("hook-ask offered PR 40's answer for PR 41: %s", out)
	}
	if out := f.hookAsk("proj1", "Should we merge PR 40?"); !strings.Contains(out, id) {
		t.Fatalf("hook-ask did not offer PR 40's answer for PR 40: %q", out)
	}
}

// failOnce puts a tafereel in front of the real one that fails the first
// call of verb, as when a write is refused halfway through a command.
func (f *fixture) failOnce(verb string) {
	real, mark := tafereelBin(f.t), filepath.Join(f.dir, "failed-"+verb)
	stub := filepath.Join(f.dir, "tafereel-"+verb)
	os.WriteFile(stub, []byte(fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = %s ] && [ ! -e '%s' ]; then : > '%s'; echo refused >&2; exit 1; fi\nexec '%s' \"$@\"\n", verb, mark, mark, real)), 0o755)
	f.env = append(f.env, "ASKS_TAFEREEL="+stub)
}

func TestAnAskLeftOpenByAHalfFinishedCommandCanStillBeAnswered(t *testing.T) {
	for _, tc := range []struct{ name, verb, again string }{
		{"the add stopped before its question", "ask", "yes, rotate it"},
		{"the answer was saved but not closed", "close", "yes, rotate it"},
		{"the saved answer is then replaced", "close", "no, wait for March"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.failOnce(tc.verb)
			out, ok := f.asks("proj1", "add", "Rotate the lighthouse keyring?", "--why", "the audit waits")
			if tc.verb == "ask" && ok {
				t.Fatalf("the add did not fail: %s", out)
			}
			id := "A-1"
			if tc.verb == "close" {
				id = idOf(t, out)
				f.refused("proj1", "did not close it", "answer", id, "yes, rotate it")
			}
			f.must("proj1", "answer", id, tc.again)
			if out := f.must("proj1", "search", "rotate lighthouse keyring"); !strings.Contains(out, "answer: "+tc.again) || strings.Contains(out, "open since") {
				t.Fatalf("the ask was not closed with its answer: %s", out)
			}
		})
	}
}
