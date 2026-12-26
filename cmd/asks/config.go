package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

type cfg struct {
	tafereel, clone, keys, person, agent, root, state, links, onAnswer, onClarify string
	groups                                                                        []string
	today                                                                         time.Time
}

func config() cfg {
	home, _ := os.UserHomeDir()
	file := readConfigFile(configPath(home), home)
	env := func(k, d string) string {
		if v := os.Getenv(k); v != "" {
			return v
		}
		if v := file[k]; v != "" {
			return v
		}
		return d
	}
	c := cfg{
		tafereel: env("ASKS_TAFEREEL", "tafereel"),
		clone:    env("ASKS_CLONE", filepath.Join(home, ".local/share/tafereel/asks")),
		keys:     env("ASKS_KEYS", filepath.Join(home, ".config/tafereel/asks")),
		person:   env("ASKS_PERSON", defaultPerson()),
		agent:    env("ASKS_AGENT", "asks"),
		root:     env("ASKS_ROOT", ""),
		state:    env("ASKS_STATE", filepath.Join(home, ".local/state/asks")),
		links:    env("ASKS_LINKS", filepath.Join(home, ".config/tafereel/asks/links")),
		onAnswer: env("ASKS_ON_ANSWER", ""), onClarify: env("ASKS_ON_CLARIFY", ""),
		today: today(),
	}
	for _, g := range strings.Split(env("ASKS_GROUPS", ""), ",") {
		if g = strings.TrimSpace(g); g != "" {
			c.groups = append(c.groups, g)
		}
	}
	return c
}

// today is midnight at the start of the current day.
func today() time.Time {
	d := time.Now()
	if t, err := time.ParseInLocation(time.DateOnly, os.Getenv("ASKS_TODAY"), time.Local); err == nil {
		d = t // test-only: the tests fix the date; not a user setting
	}
	return time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, time.Local)
}

// configKeys are the settings the config file may hold; the environment
// overrides each one.
var configKeys = []string{"ASKS_TAFEREEL", "ASKS_CLONE", "ASKS_KEYS", "ASKS_PERSON", "ASKS_AGENT", "ASKS_ROOT",
	"ASKS_GROUPS", "ASKS_STATE", "ASKS_LINKS", "ASKS_ON_ANSWER", "ASKS_ON_CLARIFY"}

// configPath is $ASKS_CONFIG, else $XDG_CONFIG_HOME/asks/config, else
// ~/.config/asks/config.
func configPath(home string) string {
	if p := os.Getenv("ASKS_CONFIG"); p != "" {
		return p
	}
	if x := os.Getenv("XDG_CONFIG_HOME"); x != "" {
		return filepath.Join(x, "asks", "config")
	}
	return filepath.Join(home, ".config", "asks", "config")
}

// readConfigFile reads KEY=value lines, so cron, hooks and shells share one
// set of settings without each exporting them. Blank lines and lines
// starting with # are skipped, a value starting with ~/ is under home, and
// a key outside configKeys is reported on stderr and ignored. A missing
// file is no settings.
func readConfigFile(path, home string) map[string]string {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	m := map[string]string{}
	for i, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if !ok || !slices.Contains(configKeys, k) {
			fmt.Fprintf(os.Stderr, "asks: %s line %d: not a setting (the settings are %s); ignored\n", path, i+1, strings.Join(configKeys, ", "))
			continue
		}
		if rest, ok := strings.CutPrefix(v, "~/"); ok {
			v = filepath.Join(home, rest)
		}
		m[k] = v
	}
	return m
}

// defaultPerson is the login name, lower-cased, when it is a valid id; the
// setup script uses the same default, so the two agree without config.
func defaultPerson() string {
	if u, err := user.Current(); err == nil {
		if n := strings.ToLower(u.Username); projectRe.MatchString(n) {
			return n
		}
	}
	return "me"
}

var projectRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// mainRepo is the main checkout of the repository the working directory is
// in, so every worktree of one repository resolves to the same project.
func mainRepo() (string, bool) {
	out, err := exec.Command("git", "rev-parse", "--path-format=absolute", "--git-common-dir").Output()
	if err != nil {
		return "", false
	}
	common := strings.TrimSpace(string(out))
	dir := common
	if filepath.Base(common) == ".git" {
		dir = filepath.Dir(common)
	}
	if d, err := filepath.EvalSymlinks(dir); err == nil {
		dir = d
	}
	return dir, true
}

// projectHere is the project the working directory belongs to.
//
// With ASKS_ROOT unset it is the base name of the main checkout of the git
// repository the directory is in. With ASKS_ROOT set, the main checkout must
// sit directly under the root, or directly under one of the ASKS_GROUPS
// directories inside it, and the project is that directory's name.
func (c cfg) projectHere() (string, error) {
	dir, inGit := mainRepo()
	if c.root == "" {
		if !inGit {
			return "", errors.New("refused: not inside a git repository; run from a project, or pass --project NAME")
		}
		return filepath.Base(dir), nil
	}
	if !inGit {
		dir, _ = os.Getwd()
		if d, err := filepath.EvalSymlinks(dir); err == nil {
			dir = d
		}
	}
	root, _ := filepath.EvalSymlinks(c.root)
	rel, err := filepath.Rel(root, dir)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return "", fmt.Errorf("refused: %s is not inside a project under %s; run from a project, or pass --project NAME", dir, c.root)
	}
	parts := strings.Split(rel, string(filepath.Separator))
	if slices.Contains(c.groups, parts[0]) {
		if len(parts) < 2 {
			return "", fmt.Errorf("refused: %s holds projects but is not one; run from one of its repos, or pass --project NAME", dir)
		}
		return parts[1], nil
	}
	return parts[0], nil
}

// worktreeHere names the checkout a session runs in, for a repository that
// has more than one worktree: "main" in the main checkout, else the linked
// worktree's directory name. A repository with one checkout gets "", and so
// does a directory outside git.
func (c cfg) worktreeHere() string {
	main, ok := mainRepo()
	if !ok {
		return ""
	}
	list, err := exec.Command("git", "worktree", "list", "--porcelain").Output()
	if err != nil || strings.Count(string(list), "\nworktree ")+1 < 2 {
		return ""
	}
	top, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return ""
	}
	t, _ := filepath.EvalSymlinks(strings.TrimSpace(string(top)))
	if t == main {
		return "main"
	}
	if n := strings.ToLower(filepath.Base(t)); projectRe.MatchString(n) {
		return n
	}
	return ""
}

// validProject refuses a name that is not a project name, and, with
// ASKS_ROOT set, one that has no directory under the root or a group.
func (c cfg) validProject(p string) error {
	if !projectRe.MatchString(p) {
		return fmt.Errorf("refused: %q is not a project name (lower case, digits, . _ -)", p)
	}
	if c.root == "" {
		return nil
	}
	if slices.Contains(c.groups, p) {
		return fmt.Errorf("refused: %s holds projects but is not one", filepath.Join(c.root, p))
	}
	for _, d := range append([]string{""}, c.groups...) {
		if fi, err := os.Stat(filepath.Join(c.root, d, p)); err == nil && fi.IsDir() {
			return nil
		}
	}
	where := filepath.Join(c.root, p)
	if len(c.groups) > 0 {
		where += " (or under " + strings.Join(c.groups, ", ") + ")"
	}
	return fmt.Errorf("refused: no project directory %s", where)
}

// link is how asks reaches another tafereel workspace whose tasks an ask may
// block: where it is (a clone URL, or a local repository), and who signs
// there, with which key and roots. The links file holds one per line:
//
//	<name> <https URL or repo path> <signer id> <key file> <roots file>
type link struct{ at, as, key, roots string }

func (c cfg) link(name string) (link, error) {
	b, err := os.ReadFile(c.links)
	if err != nil {
		return link{}, fmt.Errorf("no links file: %w", err)
	}
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) == 5 && f[0] == name {
			return link{at: f[1], as: f[2], key: f[3], roots: f[4]}, nil
		}
	}
	return link{}, fmt.Errorf("no workspace %q in %s", name, c.links)
}

// comment posts text on task in l's workspace. A clone URL needs a GitHub
// token, taken from the GitHub CLI at the call and never written down.
func (l link) comment(tf, task, text string) error {
	where := "-repo"
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "TAFEREEL_") })
	if strings.HasPrefix(l.at, "https://") {
		where = "-clone"
		tok, err := exec.Command("gh", "auth", "token").Output()
		if err != nil {
			return fmt.Errorf("no GitHub token: %w", err)
		}
		env = append(env, "TAFEREEL_GITHUB_TOKEN="+strings.TrimSpace(string(tok)))
	}
	cmd := exec.Command(tf, "comment", where, l.at, "-as", l.as, "-key", l.key, "-roots", l.roots, "-task", task, "-text", text)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// validTask refuses a --task or link target that is not WORKSPACE:ID with a
// workspace the links file names.
func (c cfg) validTask(ref string) error {
	name, id, ok := strings.Cut(ref, ":")
	if !ok || strings.TrimSpace(id) == "" {
		return fmt.Errorf("refused: the task is WORKSPACE:ID, e.g. acme-tasks:ENG-12, not %q", ref)
	}
	if _, err := c.link(name); err != nil {
		return fmt.Errorf("refused: the task names %v", err)
	}
	return nil
}
