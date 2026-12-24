package main

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// snoozeLabel is the label that puts an ask off: snoozed:YYYY-MM-DD.
const snoozeLabel = "snoozed:"

// snoozeDate is the date the ask was put off until, "" when it never was.
// Two machines can each add a label before either sees the other's; the
// later date holds.
func (t task) snoozeDate() string {
	d := ""
	for _, l := range t.Lists["labels"] {
		if v, ok := strings.CutPrefix(l, snoozeLabel); ok {
			d = max(d, v)
		}
	}
	return d
}

// snoozed is whether the ask is put off past today. It is back on its date.
func (w *ws) snoozed(t task) bool { return t.snoozeDate() > w.c.today.Format(time.DateOnly) }

// snooze puts an open ask off until day, or with day "" brings it back. The
// ask stays open and keeps its due date.
func (w *ws) snooze(id, day string) (string, error) {
	t, err := w.find(id)
	if err != nil {
		return "", err
	}
	if t.ID[0] != 'a' {
		return "", fmt.Errorf("%s is a loose end, and only an ask can be snoozed", shortID(t.ID))
	}
	var args []string
	has := false
	for _, l := range t.Lists["labels"] {
		if l == snoozeLabel+day {
			has = true
		} else if strings.HasPrefix(l, snoozeLabel) {
			args = append(args, "-remove", "labels="+l)
		}
	}
	if day != "" && !has {
		args = append(args, "-add", "labels="+snoozeLabel+day)
	}
	if len(args) > 0 {
		if err := w.write("fields", "asks", append([]string{"-task", t.ID}, args...)...); err != nil {
			return "", err
		}
	}
	if day == "" {
		return fmt.Sprintf("ok %s is no longer snoozed\n", shortID(t.ID)), nil
	}
	return fmt.Sprintf("ok %s snoozed until %s\n", shortID(t.ID), day), nil
}

var spanRe = regexp.MustCompile(`^([0-9]{1,3}) ?([dwm])$`)

// parseDay reads the date an ask is put off until: 2027-01-15, jan 15,
// 15 january, jan 15 2027, tomorrow, or 3d, 3w, 3m from today. A month and
// day with no year is the next one to come. Today or earlier is refused.
func parseDay(s string, today time.Time) (string, error) {
	s = strings.Join(strings.Fields(strings.ToLower(strings.ReplaceAll(s, ",", " "))), " ")
	if s == "" {
		return "", errors.New("no date given; write 2027-01-15, jan 15 or 3w")
	}
	var d time.Time
	if m := spanRe.FindStringSubmatch(s); m != nil {
		n, _ := strconv.Atoi(m[1])
		switch m[2] {
		case "d":
			d = today.AddDate(0, 0, n)
		case "w":
			d = today.AddDate(0, 0, 7*n)
		case "m":
			d = today.AddDate(0, n, 0)
		}
	} else if s == "tomorrow" {
		d = today.AddDate(0, 0, 1)
	} else {
		try := func(v string) bool {
			i := slices.IndexFunc([]string{time.DateOnly, "Jan 2 2006", "January 2 2006", "2 Jan 2006", "2 January 2006"}, func(layout string) bool {
				t, err := time.ParseInLocation(layout, v, today.Location())
				if err == nil {
					d = t
				}
				return err == nil
			})
			return i >= 0
		}
		year := today.Year()
		if !try(s) && !(try(fmt.Sprintf("%s %d", s, year)) && d.After(today)) && !try(fmt.Sprintf("%s %d", s, year+1)) {
			return "", fmt.Errorf("%q is not a date; write 2027-01-15, jan 15 or 3w", s)
		}
	}
	day := d.Format(time.DateOnly)
	if !d.After(today) {
		return "", fmt.Errorf("%s is not after today", day)
	}
	return day, nil
}
