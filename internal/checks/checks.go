// Package checks holds the check kinds that asks and asksweep share. A check
// is never handed to a shell: each kind validates its argument against a
// strict pattern and runs a fixed, read-only argv (or an in-process read). A
// check whose kind is not listed here is a check error and is never run.
package checks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
)

// Outcome is what one run of a check found.
type Outcome int

const (
	Open    Outcome = iota // the condition does not hold yet
	Settled                // the condition holds
	Errored                // the check could not tell; never counts as settled
	Cached                 // a caller's marker for a result it did not run again
)

// Kind is one check kind: whether it needs the network, and how it runs.
type Kind struct {
	Network bool
	Run     func(ctx context.Context, arg string) (Outcome, string)
}

var kinds = map[string]Kind{
	"file":         {false, checkFile},
	"git-contains": {false, checkGitContains},
	"doppler":      {true, checkDoppler},
	"pr-merged":    {true, checkPRMerged},
	"gh-replied":   {true, checkGHReplied},
	"linear-state": {true, checkLinearState},
}

// order is the one order every listing of the kinds uses.
var order = []string{"file", "git-contains", "pr-merged", "gh-replied", "doppler", "linear-state"}

// usages are kept apart from kinds so the check funcs can quote them.
var usages = map[string]string{
	"file":         "file:<absolute or ~/ path>",
	"git-contains": "git-contains:<repo dir>:<ref>:<sha or path>",
	"doppler":      "doppler:<project>/<config>/<KEY>",
	"pr-merged":    "pr-merged:<owner/repo>#<n>",
	"gh-replied":   "gh-replied:<owner/repo>#<n>",
	"linear-state": "linear-state:<ID>=<State>[,<State>...]",
}

var (
	kindRe      = regexp.MustCompile(`^([a-z][a-z-]*):(.+)$`)
	dopplerRe   = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9_-]*)/([A-Za-z0-9][A-Za-z0-9_-]*)/([A-Za-z0-9][A-Za-z0-9_]*)$`)
	prRe        = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9_.-]*/[A-Za-z0-9][A-Za-z0-9_.-]*)#([0-9]+)$`)
	linearRe    = regexp.MustCompile(`^([A-Z][A-Z0-9]*-[0-9]+)=([A-Za-z][A-Za-z ]*(?:,[A-Za-z][A-Za-z ]*)*)$`)
	gitRe       = regexp.MustCompile(`^(~?/[^:]+):([A-Za-z0-9][A-Za-z0-9._/-]*):([A-Za-z0-9][A-Za-z0-9._/-]*)$`)
	shellMeta   = regexp.MustCompile("[|;&$`<>(){}\\\\\"'*?\\[\\]!]")
	shaRe       = regexp.MustCompile(`^[0-9a-f]{7,40}$`)
	LinearMCP   string // .mcp.json to read a Linear token from when the env has none
	linearToken string
)

// Parse splits "kind:arg". An unknown kind or a malformed argument is
// returned as an error and nothing runs.
func Parse(spec string) (Kind, string, error) {
	m := kindRe.FindStringSubmatch(strings.TrimSpace(spec))
	if m == nil {
		return Kind{}, "", fmt.Errorf("refused: not <kind>:<arg>; kinds are %s", KindList())
	}
	if shellMeta.MatchString(m[2]) {
		return Kind{}, "", fmt.Errorf("refused: shell metacharacter in %q; checks never run through a shell", m[2])
	}
	k, ok := kinds[m[1]]
	if !ok {
		return Kind{}, "", fmt.Errorf("refused: unknown kind %q; kinds are %s", m[1], KindList())
	}
	return k, m[2], nil
}

// Validate is Parse plus the kind's own argument pattern, so a check that
// could never run is refused when it is written, not found at the next sweep.
func Validate(spec string) error {
	_, arg, err := Parse(spec)
	if err != nil {
		return err
	}
	name := kindRe.FindStringSubmatch(strings.TrimSpace(spec))[1]
	var ok bool
	switch name {
	case "file":
		p := expand(arg)
		ok = filepath.IsAbs(p) && !strings.ContainsAny(p, " \t")
	case "git-contains":
		ok = gitRe.MatchString(arg)
	case "doppler":
		ok = dopplerRe.MatchString(arg)
	case "pr-merged", "gh-replied":
		ok = prRe.MatchString(arg)
	case "linear-state":
		ok = linearRe.MatchString(arg)
	}
	if !ok {
		return fmt.Errorf("refused: %s", Usage(name))
	}
	return nil
}

// Usage is the copyable form of one kind.
func Usage(name string) string { return usages[name] }

// Menu lists every kind's copyable form, one per line.
func Menu() string {
	var b strings.Builder
	for _, n := range order {
		b.WriteString("  " + usages[n] + "\n")
	}
	return b.String()
}

// KindList names every kind on one line, in the same order as Menu.
func KindList() string { return strings.Join(order, ", ") }

func expand(p string) string {
	if strings.HasPrefix(p, "~/") {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, p[2:])
	}
	return p
}

func checkFile(_ context.Context, arg string) (Outcome, string) {
	p := expand(arg)
	if !filepath.IsAbs(p) || strings.ContainsAny(p, " \t") {
		return Errored, "refused: file path must be absolute or ~/, with no spaces"
	}
	_, err := os.Stat(p)
	switch {
	case err == nil:
		return Settled, ""
	case errors.Is(err, os.ErrNotExist):
		return Open, ""
	default:
		return Errored, err.Error()
	}
}

func checkGitContains(ctx context.Context, arg string) (Outcome, string) {
	m := gitRe.FindStringSubmatch(arg)
	if m == nil {
		return Errored, "refused: " + usages["git-contains"]
	}
	dir, ref, target := expand(m[1]), m[2], m[3]
	if code, err := run(ctx, nil, "git", "-C", dir, "rev-parse", "--verify", "--quiet", ref+"^{commit}"); err != nil || code != 0 {
		return Errored, fmt.Sprintf("ref %s not found (exit %d)", ref, code)
	}
	if shaRe.MatchString(target) {
		code, err := run(ctx, nil, "git", "-C", dir, "merge-base", "--is-ancestor", target, ref)
		return byExit(code, err)
	}
	code, err := run(ctx, nil, "git", "-C", dir, "cat-file", "-e", ref+":"+target)
	if err != nil {
		return Errored, err.Error()
	}
	if code == 0 {
		return Settled, ""
	}
	return Open, ""
}

func checkDoppler(ctx context.Context, arg string) (Outcome, string) {
	m := dopplerRe.FindStringSubmatch(arg)
	if m == nil {
		return Errored, "refused: " + usages["doppler"]
	}
	// --only-names: the CLI is asked for names alone, so no value is ever fetched.
	var out bytes.Buffer
	code, err := run(ctx, &out, "doppler", "secrets", "--only-names", "--json", "-p", m[1], "-c", m[2])
	if err != nil {
		return Errored, err.Error()
	}
	if code != 0 {
		return Errored, fmt.Sprintf("doppler exit %d", code)
	}
	var names map[string]json.RawMessage
	if err := json.Unmarshal(out.Bytes(), &names); err != nil {
		return Errored, "doppler output not JSON"
	}
	if _, ok := names[m[3]]; ok {
		return Settled, ""
	}
	return Open, ""
}

func checkPRMerged(ctx context.Context, arg string) (Outcome, string) {
	m := prRe.FindStringSubmatch(arg)
	if m == nil {
		return Errored, "refused: " + usages["pr-merged"]
	}
	var out bytes.Buffer
	code, err := run(ctx, &out, "gh", "pr", "view", m[2], "-R", m[1], "--json", "state", "-q", ".state")
	if err != nil {
		return Errored, err.Error()
	}
	if code != 0 {
		return Errored, fmt.Sprintf("gh exit %d", code)
	}
	if strings.TrimSpace(out.String()) == "MERGED" {
		return Settled, ""
	}
	return Open, ""
}

// checkGHReplied settles once the issue or pull request is no longer open, or
// its last comment is by the repository's owner: the reply it was waiting for.
// A pull request review is not a comment and does not count.
func checkGHReplied(ctx context.Context, arg string) (Outcome, string) {
	m := prRe.FindStringSubmatch(arg)
	if m == nil {
		return Errored, "refused: " + usages["gh-replied"]
	}
	var out bytes.Buffer
	code, err := run(ctx, &out, "gh", "api", "repos/"+m[1]+"/issues/"+m[2], "--jq", `"\(.state) \(.comments)"`)
	if err != nil {
		return Errored, err.Error()
	}
	if code != 0 {
		return Errored, fmt.Sprintf("gh exit %d", code)
	}
	f := strings.Fields(out.String())
	if len(f) != 2 {
		return Errored, "gh api output not \"state comments\""
	}
	if f[0] != "open" {
		return Settled, ""
	}
	if f[1] == "0" {
		return Open, ""
	}
	out.Reset()
	code, err = run(ctx, &out, "gh", "api", "repos/"+m[1]+"/issues/"+m[2]+"/comments?per_page=1&page="+f[1], "--jq", ".[0].user.login")
	if err != nil {
		return Errored, err.Error()
	}
	if code != 0 {
		return Errored, fmt.Sprintf("gh exit %d", code)
	}
	owner := m[1][:strings.Index(m[1], "/")]
	if strings.EqualFold(strings.TrimSpace(out.String()), owner) {
		return Settled, ""
	}
	return Open, ""
}

func checkLinearState(ctx context.Context, arg string) (Outcome, string) {
	m := linearRe.FindStringSubmatch(arg)
	if m == nil {
		return Errored, "refused: " + usages["linear-state"]
	}
	tok := linearAuth()
	if tok == "" {
		return Errored, "no Linear token (" + linearSources() + ")"
	}
	body, _ := json.Marshal(map[string]any{
		"query":     `query($id:String!){issue(id:$id){state{name}}}`,
		"variables": map[string]string{"id": m[1]},
	})
	req, _ := http.NewRequestWithContext(ctx, "POST", "https://api.linear.app/graphql", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return Errored, "timeout"
		}
		return Errored, "linear request failed"
	}
	defer resp.Body.Close()
	var r struct {
		Data struct {
			Issue *struct {
				State struct{ Name string } `json:"state"`
			} `json:"issue"`
		} `json:"data"`
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode != 200 || json.Unmarshal(b, &r) != nil || r.Data.Issue == nil {
		return Errored, fmt.Sprintf("linear HTTP %d", resp.StatusCode)
	}
	for _, s := range strings.Split(m[2], ",") {
		if strings.EqualFold(strings.TrimSpace(s), r.Data.Issue.State.Name) {
			return Settled, ""
		}
	}
	return Open, ""
}

// linearSources names where linearAuth looks for a token, for the error
// shown when it finds none.
func linearSources() string {
	s := "LINEAR_API_TOKEN or LINEAR_API_KEY"
	if LinearMCP != "" {
		s = "LINEAR_API_TOKEN, LINEAR_API_KEY, or " + LinearMCP
	}
	return s
}

func linearAuth() string {
	if linearToken != "" {
		return linearToken
	}
	t := os.Getenv("LINEAR_API_TOKEN")
	if t == "" {
		t = os.Getenv("LINEAR_API_KEY")
	}
	if t == "" && LinearMCP != "" {
		var cfg struct {
			MCPServers map[string]struct {
				Env map[string]string `json:"env"`
			} `json:"mcpServers"`
		}
		if b, err := os.ReadFile(LinearMCP); err == nil && json.Unmarshal(b, &cfg) == nil {
			for _, s := range cfg.MCPServers {
				if v := s.Env["LINEAR_API_TOKEN"] + s.Env["LINEAR_API_KEY"]; v != "" {
					t = v
					break
				}
			}
		}
	}
	if strings.HasPrefix(t, "lin_oauth") {
		t = "Bearer " + t
	}
	linearToken = t
	return t
}

// run executes a fixed argv (never a shell) in its own process group, killed
// as a group on timeout. Stdout goes to out when given, else nowhere; stderr is
// always discarded. Returns the exit code, or an error for a start failure or
// timeout.
func run(ctx context.Context, out io.Writer, name string, argv ...string) (int, error) {
	c := exec.CommandContext(ctx, name, argv...)
	home, _ := os.UserHomeDir()
	c.Dir = home
	if out != nil {
		c.Stdout = out
	}
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.Cancel = func() error { return syscall.Kill(-c.Process.Pid, syscall.SIGKILL) }
	c.WaitDelay = 500 * time.Millisecond
	err := c.Run()
	if ctx.Err() != nil {
		return -1, errors.New("timeout")
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode(), nil
	}
	if err != nil {
		return -1, err
	}
	return 0, nil
}

func byExit(code int, err error) (Outcome, string) {
	switch {
	case err != nil:
		return Errored, err.Error()
	case code == 0:
		return Settled, ""
	case code == 1:
		return Open, ""
	default:
		return Errored, fmt.Sprintf("exit %d", code)
	}
}
