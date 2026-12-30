package main

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"herdctrl/internal/pact"
)

// While a teammate's agent works, herdctrl puts what is done so far in the box, sealed for the sender. When the taker's
// computer sleeps, closes or dies, the sender can take the task back with the last save.

// quietAfter is how long after the last save the sender hears that the taker's computer may be off.
const quietAfter = 10 * time.Minute

var (
	errTakenBack = sorry("the sender took this task back")
	errGivenBack = sorry("you gave this task back")
	errHeld      = sorry("another computer of yours, such as your cloud machine, went on with this task")
)

func isOver(err error) bool {
	return errors.Is(err, errTakenBack) || errors.Is(err, errGivenBack) || errors.Is(err, errHeld)
}

func saveEvery() time.Duration { return every("HERDCTRL_SAVE_EVERY", 2*time.Minute) }

// save sends what is done so far, when something changed since the last save. It gives an error only when the task is
// over here. Any other problem can wait for the next save.
func (a *app) save(p *parcel, work string) (over error) {
	if p.back != nil { // The sender has a result already, and a save would replace it.
		return nil
	}
	// The agent has the terminal, so a question about a password must fail and not wait.
	usual := p.by
	p.by = usual.within(time.Minute)
	defer func() { p.by = usual }()
	// Nobody looked at these files, so one that looks like a secret stays here, also when I named it with --include.
	done, _, err := collect(p.Task, work, nil, a.mine())
	if err != nil {
		return nil
	}
	saved, sealed := a.unfinished(p, done)
	if saved == nil {
		err = a.lookAgain(p, "")
	} else if err = a.put(p, "save", map[string][]byte{"saved": sealed}); err == nil {
		p.saved, p.rawSaved = saved, sealed
	}
	if isOver(err) {
		return err
	} else if err == nil {
		_ = noteReply(work, p) // It may have come while the agent worked.
	}
	return nil
}

// unfinished turns what is done into a save. It gives nothing when that holds nothing new, or is too large to send.
func (a *app) unfinished(p *parcel, done Result) (*Result, []byte) {
	if p.saved == nil && len(done.Patch) == 0 && done.Summary == "" && done.Note == "" {
		return nil, nil
	}
	done.Kind = "saved"
	done.Note = strings.TrimSpace(notFinished + "herdctrl saved this while the task was still open.\n\n" + done.Note)
	if p.saved != nil && same(*p.saved, done) {
		return nil, nil
	}
	done.Sent = time.Now().UTC()
	sealed, err := a.seal(done, p.From)
	if err != nil || len(sealed) > pact.MostFile {
		return nil, nil
	}
	return &done, sealed
}

// These stand in results that older versions sent, and in what each version writes down of them.
const (
	noteHeading = "## Return note\n\n"
	notFinished = "Not finished. " // herdctrl begins the note with it when the agent stopped before
)

// halfDone says whether the text of a result says so.
func halfDone(text string) bool { return strings.Contains(text, noteHeading+notFinished) }

// takeBack brings in what a task has come to. A save becomes its result first.
func (a *app) takeBack(r repo, p *parcel) (said string, err error) {
	if err := a.letsIn(*p, true); err != nil {
		return "", err
	}
	if p.back == nil {
		if err := a.takeOver(p); err != nil {
			return "", err
		}
	}
	return a.bring(r, *p)
}

// takeOver ends a task for the person who has it, and makes the last save its result. Their next push then fails, and
// their agent stops.
func (a *app) takeOver(p *parcel) error {
	tip, err := p.by.change(p, "takeover", nil)
	if err != nil {
		return errors.Join(sorry("it changed just now. Look again before you take it back"), err)
	}
	p.tip, p.back, p.rawBack, p.saved, p.rawSaved = tip, p.saved, p.rawSaved, nil, nil
	return nil
}

// progress says when the task was last saved. A save comes only when something changed, so an old one proves nothing.
func (p parcel) progress(now time.Time) string {
	if p.claim == nil {
		return ""
	}
	said, last := "", p.claim.Sent
	if p.saved != nil {
		said, last = "Last saved "+ago(now.Sub(p.saved.Sent))+".", p.saved.Sent
	}
	if p.reply != nil && p.reply.Sent.After(last) {
		last = p.reply.Sent
	}
	if p.declined() || p.asks() || now.Sub(last) < quietAfter {
		return said
	}
	if p.saved == nil {
		return "Nothing is saved yet. Their computer may be asleep or closed, their agent may have changed nothing, or their herdctrl is too old to save."
	}
	return said + " Their agent has changed nothing since then, or their computer is asleep, closed or offline."
}

func ago(d time.Duration) string {
	switch n := int(d.Minutes()); {
	case n < 1:
		return "just now"
	case n == 1:
		return "1 minute ago"
	case n < 120:
		return fmt.Sprintf("%d minutes ago", n)
	default:
		return fmt.Sprintf("%d hours ago", n/60)
	}
}
