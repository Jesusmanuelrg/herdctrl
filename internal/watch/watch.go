// Package watch shows a person what was run on their machine. It asks Boat itself, with a key that can only read, and only
// that one machine. Our server is not in between, so it cannot hide a line.
//
// This file is in two repositories, and is the same in both: internal/watch of the cloud, for its command, and watch of
// herdctrl, for the app. A test of the cloud fails when they differ.
package watch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"
)

// Boat is where its API is.
const Boat = "https://boat.dev/api/v1"

const (
	// Kept is how long Boat remembers a command.
	Kept = 24 * time.Hour
	// Often is how long the app waits between two looks. It is off for a night or longer, and nothing may be forgotten
	// until it is on again.
	Often = 8 * time.Hour
	again = 30 * time.Minute    // after a look that gave no list
	stays = 30 * 24 * time.Hour // for what the person should not miss
	most  = 300                 // letters of a command
	pages = 200                 // of 100 commands each, in one look
)

// Key reads what was run on one machine.
type Key struct {
	Sandbox string `json:"sandbox"`
	Key     string `json:"key"`
	Ends    string `json:"ends"` // a day
}

type Line struct {
	At      time.Time `json:"at"`
	Did     string    `json:"did"`               // in words
	Strange bool      `json:"strange"`           // it is nothing that herdctrl does, so the person should ask why
	Command string    `json:"command,omitempty"` // as Boat has it, when it is not one of ours
	Times   int       `json:"times"`
}

// known are the only programs of herdctrl on the machine, each command as a whole. One with anything else in it is not ours.
var known = map[string]string{
	ours + "do week":    "herdctrl asked how much of a plan is left",
	ours + "do run":     "A task ran",
	ours + "do cover":   "Your machine stood in for your computer",
	ours + "do signin":  "The sign-in to an agent opened",
	ours + "do signout": "herdctrl signed out of a plan and deleted its login",
	ours + "do key":     "Your machine was linked to your computer",
	ours + "do link":    "Your machine was linked to your computer",
	ours + "do unlink":  "Your machine forgot your computer",
	ours + "do tokens":  "Your machine got a login that reads your projects on GitHub",
	ours + "serve":      "herdctrl started on your machine",
}

const ours = "/opt/herdctrl/bin/herdctrl-worker "

// words says what a command was. How it ran counts first: the machine asks for its work itself, so herdctrl never sends a
// command through Boat. One that came that way is from someone who holds a key for this machine, whatever it says.
func words(mode, command string) (did string, strange bool) {
	command = strings.TrimSpace(command)
	if mode != "process" {
		return "Someone ran a command that is not from herdctrl", true
	}
	if did = known[command]; did != "" {
		return did, false
	}
	if first, _, _ := strings.Cut(command, " "); strings.Contains(first, "sshd") {
		return "Someone was connected over SSH", true
	}
	return "Another program ran on the machine", false
}

// shown is a command as a person can read it. Whoever wrote it could have put signs in that change what a screen shows.
func shown(command string) string {
	text := []rune(strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return ' '
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			return -1
		}
		return r
	}, command))
	return string(text[:min(len(text), most)])
}

var errRefused = errors.New("Boat refused the key for this list")

// ErrGone means that Boat has no such machine any more, or that the key is over.
var ErrGone = errors.New("this machine or its key is no longer there")

type command struct {
	Command, Mode string
	StartedAt     time.Time
	RepeatCount   int
}

// Read lists what ran since then, the newest first. The same thing many times is one line. Whole is false when there was
// more than anyone reads, or than Boat gave: someone could have started that much to hide one command.
func Read(ctx context.Context, boat string, key Key, since time.Time) (lines []Line, whole bool, err error) {
	next := ""
	for read := range pages {
		var commands []command
		if commands, next, err = page(ctx, boat, key, since, next); err != nil {
			if read > 0 && !errors.Is(err, ErrGone) {
				return lines, false, nil
			}
			return nil, false, err
		}
		for _, c := range commands {
			did, strange := words(c.Mode, c.Command)
			text := ""
			if known[strings.TrimSpace(c.Command)] == "" || strange {
				text = shown(c.Command)
			}
			at := slices.IndexFunc(lines, func(l Line) bool {
				return l.Did == did && l.Strange == strange && (!strange || l.Command == text)
			})
			if at < 0 {
				lines, at = append(lines, Line{At: c.StartedAt, Did: did, Strange: strange, Command: text}), len(lines)
			}
			lines[at].Times += 1 + c.RepeatCount
		}
		if next == "" {
			return lines, true, nil
		}
	}
	return lines, false, nil
}

// page is one part of the list, and where the next one begins.
func page(ctx context.Context, boat string, key Key, since time.Time, from string) (commands []command, next string, err error) {
	ask := url.Values{"limit": {"100"}, "startedAfter": {since.UTC().Format(time.RFC3339)}, "include": {"repeatCount"}}
	if from != "" {
		ask.Set("cursor", from)
	}
	req, err := http.NewRequestWithContext(ctx, "GET", boat+"/sandboxes/"+url.PathEscape(key.Sandbox)+"/command-history?"+ask.Encode(), nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Authorization", "Bearer "+key.Key)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, "", errors.New("Boat cannot be reached")
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, 64<<20))
	res.Body.Close()
	if err != nil {
		return nil, "", err
	}
	var got struct {
		Code       string
		Commands   *[]command
		NextCursor string
	}
	bad := json.Unmarshal(raw, &got)
	switch {
	case res.StatusCode == http.StatusNotFound, res.StatusCode == http.StatusGone, res.StatusCode == http.StatusUnauthorized, got.Code == "api_key_expired":
		return nil, "", ErrGone
	case res.StatusCode == http.StatusForbidden:
		return nil, "", fmt.Errorf("%w (%s)", errRefused, got.Code)
	case res.StatusCode != http.StatusOK:
		return nil, "", fmt.Errorf("Boat answered %s", res.Status)
	case bad != nil || got.Commands == nil: // An answer that we do not understand is not an empty list.
		return nil, "", errors.New("Boat's answer has no list in it")
	}
	return *got.Commands, got.NextCursor, nil
}

// Seen is what a computer remembers from one look to the next.
type Seen struct {
	Key
	Tried   time.Time // the last look
	Last    time.Time // the last one that got the list
	Unread  time.Time // from here, some of what ran was in no list, because the last one was not all
	Lines   []Line    // that were in it
	Whole   bool      // and that was all
	Older   []Line    // strange ones that Boat has forgotten since
	From    time.Time // nobody looked from here
	To      time.Time // to here
	Before  time.Time // when the person's machine was last another one
	Problem string    // why there is no list now
	Exact   string    `json:",omitempty"` // what was said, when Problem does not say it
}

// Due says when the app should look again. A clock can also go back.
func (s Seen) Due(now time.Time) bool {
	wait := Often
	if s.Problem != "" || s.Sandbox == "" {
		wait = again
	}
	return now.Before(s.Tried) || now.Sub(s.Tried) >= wait
}

// Look asks Boat, and our site only for the key: when there is none here, or when Boat no longer takes it. Whatever goes
// wrong is in Problem, because it must never look like a machine where nothing happened.
func (s *Seen) Look(ctx context.Context, boat string, site func() (Key, error), now time.Time) {
	s.Tried, s.Problem, s.Exact = now, "", ""
	lines, whole, err := []Line(nil), false, ErrGone
	if s.Key.Key != "" {
		lines, whole, err = Read(ctx, boat, s.Key, now.Add(-Kept))
	}
	if errors.Is(err, ErrGone) {
		key, bad := site()
		switch {
		case bad != nil:
			s.Problem = "You cannot see what ran on your cloud machine, because herdctrl.com did not give the key for that. " + bad.Error()
			return
		case key.Sandbox == "" && s.Sandbox == "":
			return
		case key.Sandbox == "":
			s.Problem = "Your cloud machine is gone, so nothing says what ran there since."
			return
		}
		if s.Sandbox != "" && s.Sandbox != key.Sandbox {
			s.Before, s.Older = s.Last, append(s.Older, s.Lines...)
			s.Last, s.Unread, s.Lines = time.Time{}, time.Time{}, nil
		}
		if s.Key = key; key.Key == "" {
			s.Problem = "You cannot see yet what runs on your cloud machine, because the key for that is not made yet. New ones are made once a day."
			return
		}
		lines, whole, err = Read(ctx, boat, s.Key, now.Add(-Kept))
	}
	if err != nil {
		s.Problem = "The list of what ran on your cloud machine cannot be read, so this does not say whether something did. herdctrl tries again by itself."
		s.Exact = err.Error()
		return
	}
	from := s.Last
	switch {
	case !s.Unread.IsZero():
		from = s.Unread
	case from.IsZero():
		from = now.Add(-Kept)
	}
	if now.Sub(from) > Kept {
		s.From, s.To = from, now.Add(-Kept)
	}
	if s.Unread = from; whole {
		s.Unread = time.Time{}
	}
	old := append(s.Lines, s.Older...)
	s.Last, s.Lines, s.Whole, s.Older = now, lines, whole, nil
	for _, l := range old {
		same := func(o Line) bool { return o.Did == l.Did && o.Command == l.Command }
		if l.Strange && now.Sub(l.At) < stays && !slices.ContainsFunc(slices.Concat(s.Lines, s.Older), same) {
			s.Older = append(s.Older, l)
		}
	}
}

// Report is all that a person reads about it.
type Report struct {
	First string    // the sentence that counts
	Bad   bool      // because something strange ran, or could have
	Notes []string  // what else to know
	Lines []Line    // the strange ones first
	Last  time.Time // when Boat last gave the list
}

const moment = "Mon 2 January 15:04"

func (s Seen) Report(now time.Time) Report {
	var strange, rest []Line
	for _, l := range slices.Concat(s.Lines, s.Older) {
		if l.Strange {
			strange = append(strange, l)
		} else {
			rest = append(rest, l)
		}
	}
	cut := !s.Last.IsZero() && !s.Whole
	r := Report{Bad: len(strange) > 0 || cut, Lines: append(strange, rest...), Last: s.Last}
	before := " on your cloud machine in the 24 hours before " + s.Last.Local().Format(moment) + "."
	switch {
	case len(strange) == 1:
		r.First = "Look at this: 1 command on your cloud machine is not from herdctrl."
	case len(strange) > 1:
		r.First = fmt.Sprintf("Look at this: %d commands on your cloud machine are not from herdctrl.", len(strange))
	case s.Problem != "":
		r.First = s.Problem
	case cut: // Someone could have started that many things to hide one.
		r.First = "Too much ran on your cloud machine to read it all, so this does not say whether something else than herdctrl did."
	case len(rest) == 0:
		r.First = "Nothing ran" + before
	default:
		r.First = "Only herdctrl ran commands" + before
	}
	note := func(yes bool, text string) {
		if yes {
			r.Notes = append(r.Notes, text)
		}
	}
	note(len(strange) > 0, "Ask whoever runs herdctrl.com why. If you do not know, sign out of your plans there.")
	note(len(strange) > 0 && s.Problem != "", s.Problem)
	note(s.Problem != "" && len(s.Lines) > 0, "The last list is from "+s.Last.Local().Format(moment)+".")
	note(!s.To.IsZero() && now.Sub(s.To) < stays, fmt.Sprintf("Nobody looked from %s to %s. What ran is forgotten after 24 hours, so that stays unknown.", s.From.Local().Format(moment), s.To.Local().Format(moment)))
	note(!s.Before.IsZero() && now.Sub(s.Before) < stays, "You have another machine than on "+s.Before.Local().Format("2 January")+".")
	note(cut, "There is more than this shows.")
	return r
}
