package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	chk "github.com/justinstimatze/asksweep/internal/checks"
)

// candidate is one open issue or pull request, from the search, written by
// someone other than the owner.
type candidate struct {
	Repo   string // owner/name
	Number int
	Title  string
	URL    string
	Author string
	PR     bool
}

func (c candidate) check() string { return fmt.Sprintf("gh-replied:%s#%d", c.Repo, c.Number) }

// searchHit is the part of `gh search issues --json` inbox reads.
type searchHit struct {
	Author struct {
		Login string `json:"login"`
		IsBot bool   `json:"is_bot"`
	} `json:"author"`
	IsPullRequest bool   `json:"isPullRequest"`
	Number        int    `json:"number"`
	Title         string `json:"title"`
	URL           string `json:"url"`
	Repository    struct {
		Name          string `json:"name"`
		NameWithOwner string `json:"nameWithOwner"`
	} `json:"repository"`
}

// candidates keeps the hits written by a person other than owner. A bot's
// issue or pull request (Dependabot, CI) is not someone waiting for a reply.
func candidates(out []byte, owner string) ([]candidate, error) {
	var hits []searchHit
	if err := json.Unmarshal(out, &hits); err != nil {
		return nil, fmt.Errorf("gh search output not JSON: %w", err)
	}
	var cs []candidate
	for _, h := range hits {
		login := h.Author.Login
		if h.Author.IsBot || strings.HasSuffix(login, "[bot]") || strings.HasPrefix(login, "app/") || strings.EqualFold(login, owner) {
			continue
		}
		cs = append(cs, candidate{Repo: h.Repository.NameWithOwner, Number: h.Number, Title: h.Title, URL: h.URL, Author: login, PR: h.IsPullRequest})
	}
	return cs, nil
}

// inbox files an ask for each open issue or pull request on owner's
// repositories that someone else opened and owner has not had the last word
// on. Each ask carries a gh-replied check, so the sweep closes it once owner
// replies or the item closes, and an item already filed is not filed again.
// An item goes to the project named like its repository when that project
// exists, else to fallback.
func (w *ws) inbox(owner, fallback string) (string, error) {
	if owner == "" {
		return "", errors.New(`inbox needs --owner, the GitHub login whose repositories it reads: asks inbox --owner alice --project github`)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "gh", "search", "issues", "--owner", owner, "--state", "open",
		"--limit", "500", "--json", "author,isPullRequest,number,title,url,repository").Output()
	if err != nil {
		return "", fmt.Errorf("gh search issues: %w", err)
	}
	cs, err := candidates(out, owner)
	if err != nil {
		return "", err
	}
	tasks, _, err := w.export()
	if err != nil {
		return "", err
	}
	filed := map[string]bool{}
	for _, t := range tasks {
		if t.open() && strings.HasPrefix(t.sec("check"), "gh-replied:") {
			filed[t.sec("check")] = true
		}
	}
	var b strings.Builder
	added, waiting, errs := 0, 0, 0
	for _, c := range cs {
		spec := c.check()
		if filed[spec] {
			waiting++
			continue
		}
		k, arg, err := chk.Parse(spec)
		if err != nil {
			return b.String(), err
		}
		cctx, ccancel := context.WithTimeout(context.Background(), 20*time.Second)
		res, detail := k.Run(cctx, arg)
		ccancel()
		time.Sleep(time.Second) // one shared GitHub token on this host; no bursts
		switch res {
		case chk.Settled:
			continue
		case chk.Errored:
			errs++
			fmt.Fprintf(&b, "check error on %s#%d: %s\n", c.Repo, c.Number, detail)
			continue
		}
		proj := fallback
		name := c.Repo[strings.Index(c.Repo, "/")+1:]
		if w.c.validProject(name) == nil {
			proj = name
		}
		if proj == "" {
			errs++
			fmt.Fprintf(&b, "no project for %s#%d: no project directory %s and no --project\n", c.Repo, c.Number, name)
			continue
		}
		kind := "issue"
		if c.PR {
			kind = "pull request"
		}
		q := fmt.Sprintf("Reply to %s's %s on %s: %q (#%d)", c.Author, kind, name, c.Title, c.Number)
		why := fmt.Sprintf("[outside] %s is waiting on a reply: %s. Closes by itself once %s comments there or it is closed.", c.Author, c.URL, owner)
		res2, err := w.add(proj, "", q, why, spec, w.c.today.AddDate(0, 0, 7).Format(time.DateOnly), "", "", true, nil)
		if err != nil {
			return b.String(), err
		}
		added++
		b.WriteString(res2)
	}
	fmt.Fprintf(&b, "inbox: %d from others, %d filed now, %d already filed, %d errors\n", len(cs), added, waiting, errs)
	return b.String(), nil
}
