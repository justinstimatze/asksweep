// Command asksweep deletes answered lines from a markdown file of open asks.
//
// Each ask line may carry a trailing HTML comment:
//
//	<!-- settled: <kind>:<arg> -->   a read-only check from checks.go
//	<!-- expires: YYYY-MM-DD -->      judgement ask; stale after this date
//
// The sweep runs every settled check concurrently under a per-check timeout and
// a total budget, deletes the lines whose check passed, and appends each
// removal to <file>.sweep.log. An unknown kind, a malformed argument, a failed
// read or a timeout is a check error, and the line stays.
package main

import (
	chk "github.com/justinstimatze/asksweep/internal/checks"
	"github.com/justinstimatze/asksweep/internal/term"
	ver "github.com/justinstimatze/asksweep/internal/version"

	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
)

// version is stamped by `make install` from the git tag.
var version = "dev"

var (
	settledRe = regexp.MustCompile(`<!--\s*settled:\s*(.*?)\s*-->`)
	expiresRe = regexp.MustCompile(`<!--\s*expires:\s*(\d{4}-\d{2}-\d{2})\s*-->`)
)

type outcome = chk.Outcome

const (
	open    = chk.Open
	settled = chk.Settled
	errored = chk.Errored
	cached  = chk.Cached
)

type check struct {
	idx     int // line index in the file as first read
	line    string
	cmd     string
	kind    chk.Kind
	arg     string
	refused string // set when the spec names no known kind; never run
	result  outcome
	detail  string
}

type cacheEntry struct {
	LastRun time.Time `json:"last_run"`
}

func main() {
	home, _ := os.UserHomeDir()
	cacheDir, err := os.UserCacheDir()
	if err != nil {
		cacheDir = filepath.Join(home, ".cache")
	}
	defFile := os.Getenv("ASKSWEEP_FILE")
	if defFile == "" {
		defFile = filepath.Join(home, "open-asks.md")
	}
	file := flag.String("file", defFile, "open-asks file; $ASKSWEEP_FILE sets the default")
	dry := flag.Bool("dry-run", false, "run checks and report, change nothing (file, log, cache)")
	hook := flag.Bool("hook", false, "SessionStart mode: print only when something changed, is stale or errored")
	perCheck := flag.Duration("timeout", 3*time.Second, "per-check timeout")
	budget := flag.Duration("budget", 4*time.Second, "total time budget for all checks")
	netTTL := flag.Duration("net-ttl", 30*time.Minute, "skip a network check that ran within this window")
	cacheFile := flag.String("cache", filepath.Join(cacheDir, "asksweep", "state.json"), "network-check cache")
	flag.StringVar(&chk.LinearMCP, "linear-mcp", "", "optional .mcp.json holding a Linear token, used when LINEAR_API_TOKEN and LINEAR_API_KEY are unset")
	showVersion := flag.Bool("version", false, "print version")
	flag.Parse()
	if *showVersion {
		fmt.Println(ver.String(version))
		return
	}
	if err := sweep(*file, *cacheFile, *dry, *hook, *perCheck, *budget, *netTTL); err != nil {
		if !*hook {
			fmt.Fprintln(os.Stderr, "asksweep:", err)
			os.Exit(1)
		}
		// A hook must never block a session start.
		fmt.Println("asksweep:", err)
	}
}

func sweep(file, cacheFile string, dry, hook bool, perCheck, budget, netTTL time.Duration) error {
	// One sweep at a time; a second concurrent session just skips.
	if !dry {
		lf, err := os.OpenFile(file+".sweep.lock", os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			return err
		}
		defer lf.Close()
		if err := syscall.Flock(int(lf.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			return nil
		}
	}

	data, err := os.ReadFile(file)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && hook {
			return nil
		}
		return err
	}
	lines := strings.Split(string(data), "\n")

	today := time.Now().Format("2006-01-02")
	var checks []*check
	var stale []string
	unchecked := 0
	for i, l := range lines {
		isAsk := strings.HasPrefix(strings.TrimSpace(l), "- ")
		m := settledRe.FindStringSubmatch(l)
		e := expiresRe.FindStringSubmatch(l)
		if e != nil && e[1] < today {
			stale = append(stale, l)
		}
		if m != nil && m[1] != "" {
			c := &check{idx: i, line: l, cmd: m[1]}
			if k, arg, err := chk.Parse(m[1]); err != nil {
				c.refused = err.Error()
			} else {
				c.kind, c.arg = k, arg
			}
			checks = append(checks, c)
		} else if e == nil && isAsk {
			unchecked++
		}
	}

	cache := loadCache(cacheFile)
	now := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	var wg sync.WaitGroup
	for _, c := range checks {
		if c.refused != "" {
			c.result, c.detail = errored, c.refused
			continue
		}
		key := hash(c.cmd)
		if c.kind.Network {
			if ent, ok := cache[key]; ok && now.Sub(ent.LastRun) < netTTL {
				c.result = cached
				continue
			}
			cache[key] = cacheEntry{LastRun: now}
		}
		wg.Add(1)
		go func(c *check) {
			defer wg.Done()
			cctx, cancel := context.WithTimeout(ctx, perCheck)
			defer cancel()
			c.result, c.detail = c.kind.Run(cctx, c.arg)
			if c.result != errored && cctx.Err() != nil {
				c.result, c.detail = errored, "timeout"
			}
		}(c)
	}
	wg.Wait()

	var removed []*check
	var errs []*check
	nOpen, nCached := 0, 0
	for _, c := range checks {
		switch c.result {
		case settled:
			removed = append(removed, c)
		case errored:
			errs = append(errs, c)
			delete(cache, hash(c.cmd)) // a broken check is retried next sweep
		case cached:
			nCached++
		default:
			nOpen++
		}
	}

	if !dry {
		if len(removed) > 0 {
			if err := deleteLines(file, removed); err != nil {
				return err
			}
		}
		saveCache(cacheFile, cache)
	}

	if hook && len(removed) == 0 && len(stale) == 0 && len(errs) == 0 {
		return nil
	}
	verb := "removed"
	if dry {
		verb = "would remove"
	}
	fmt.Printf("open-asks sweep (%s): %s %d, still open %d (%d skipped, network check ran <%s ago), check errors %d, stale %d, unchecked %d\n",
		file, verb, len(removed), nOpen+nCached, nCached, netTTL, len(errs), len(stale), unchecked)
	for _, c := range removed {
		fmt.Printf("  %s: %s\n      settled by: %s\n", verb, short(c.line), term.Clean(c.cmd))
	}
	for _, c := range errs {
		fmt.Printf("  check error (%s): %s\n      check: %s\n", term.Clean(c.detail), short(c.line), term.Clean(c.cmd))
	}
	for _, l := range stale {
		fmt.Printf("  stale (past expiry, re-raise or delete): %s\n", short(l))
	}
	return nil
}

// deleteLines removes exactly the settled lines, matched by content against a
// fresh read so edits made while checks ran survive. The file is replaced by an
// atomic rename; if it grew between the re-read and the rename (an append from
// another session), the pass is retried.
func deleteLines(file string, removed []*check) error {
	drop := map[string]int{}
	for _, c := range removed {
		drop[c.line]++
	}
	for attempt := 0; attempt < 5; attempt++ {
		before, err := os.Stat(file)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		left := map[string]int{}
		for k, v := range drop {
			left[k] = v
		}
		var out []string
		var gone []string
		for _, l := range strings.Split(string(data), "\n") {
			if left[l] > 0 {
				left[l]--
				gone = append(gone, l)
				continue
			}
			out = append(out, l)
		}
		if len(gone) == 0 {
			return nil
		}
		tmp, err := os.CreateTemp(filepath.Dir(file), ".open-asks-sweep-*")
		if err != nil {
			return err
		}
		if _, err := tmp.WriteString(strings.Join(out, "\n")); err != nil {
			tmp.Close()
			os.Remove(tmp.Name())
			return err
		}
		tmp.Close()
		_ = os.Chmod(tmp.Name(), before.Mode().Perm())
		now, err := os.Stat(file)
		if err != nil || now.Size() != before.Size() || !now.ModTime().Equal(before.ModTime()) {
			os.Remove(tmp.Name())
			time.Sleep(50 * time.Millisecond)
			continue
		}
		if err := os.Rename(tmp.Name(), file); err != nil {
			os.Remove(tmp.Name())
			return err
		}
		return appendLog(file+".sweep.log", removed, gone)
	}
	return errors.New("file kept changing during the sweep; nothing deleted")
}

func appendLog(path string, removed []*check, gone []string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	w := bufio.NewWriter(f)
	ts := time.Now().Format(time.RFC3339)
	wasGone := map[string]bool{}
	for _, l := range gone {
		wasGone[l] = true
	}
	for _, c := range removed {
		if !wasGone[c.line] {
			continue
		}
		fmt.Fprintf(w, "%s\tsettled by: %s\n\t%s\n", ts, c.cmd, c.line)
	}
	return w.Flush()
}

func hash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:8])
}

func loadCache(path string) map[string]cacheEntry {
	m := map[string]cacheEntry{}
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

func saveCache(path string, m map[string]cacheEntry) {
	cutoff := time.Now().Add(-24 * time.Hour)
	for k, v := range m {
		if v.LastRun.Before(cutoff) {
			delete(m, k)
		}
	}
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	b, _ := json.MarshalIndent(m, "", " ")
	_ = os.WriteFile(path, bytes.TrimSpace(b), 0o600)
}

func short(l string) string {
	l = strings.TrimSpace(term.Clean(settledRe.ReplaceAllString(l, "")))
	if r := []rune(l); len(r) > 140 {
		return string(r[:140]) + "…"
	}
	return l
}
