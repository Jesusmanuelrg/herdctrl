package main

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
)

// nextAgent is the first of my plans that may work in this project, other than the one that stopped, with usage left by the
// last reading and no session of its own still waiting for a reset.
func (w *watcher) nextAgent(a *app, project, stopped string, now time.Time) string {
	for _, name := range a.turns(project, false) {
		if name != stopped && w.ready(name, now) {
			return name
		}
	}
	return ""
}

func (w *watcher) ready(name string, now time.Time) bool {
	seen, ok := w.usage[name]
	return ok && seen.Problem == "" && seen.left(now) && !w.out(name, now)
}

// passedOver is the first plan of mine that would have gone on with a task, if its project allowed it.
func (w *watcher) passedOver(a *app, project, stopped string, now time.Time) *Use {
	for _, name := range a.settings.Order {
		if by, why := a.barred(name, project, false); why != "" && name != stopped && w.ready(name, now) {
			return &Use{name, why, by, true}
		}
	}
	return nil
}

func (w *watcher) out(name string, now time.Time) bool {
	for _, seen := range w.sessions {
		if s := seen.session; seen.mine && s.Agent == name && s.Stop != nil && now.Before(s.Stop.Resets) {
			return true
		}
	}
	return false
}

// nextID comes from the session and the time of the stop, so each stop is handed over at most once.
func nextID(s Session) string {
	return digest(fmt.Appendf(nil, "next\x00%s\x00%s\x00%d", s.Agent, s.ID, s.Stop.At.UnixNano()))[:16]
}

// handOver records that my agent by goes on with this stopped session, or returns the record made before. Its time is
// that of the call. The session can stop after a look began, and an earlier time would show the stop as a new one.
func (a *app) handOver(top string, s Session, by string) (Handoff, error) {
	if h, err := a.handoff(nextID(s)); err == nil {
		return h, nil
	}
	h := Handoff{ID: nextID(s), Project: top, Agent: s.Agent, Session: s.ID, Title: s.Title, By: by,
		Sent: time.Now().UTC(), Resets: s.Stop.Resets, State: "next"}
	return h, a.saveHandoff(h)
}

// goNext starts my next agent in the checkout, or the one that stopped, in its own session.
func (a *app) goNext(h Handoff) error {
	if h.State != "next" {
		return sorryf("%s already went on with this task", title(h.By))
	}
	g, err := findAgent(h.By)
	if err != nil {
		return err
	}
	var args []string
	if h.By == h.Agent {
		args, err = h.again("herdctrl: your usage limit has reset. Go on with this task where you stopped. Files here may have changed since, so look at them first.")
	} else {
		args, err = h.first()
	}
	if err != nil {
		return err
	}
	if err := os.Chdir(h.Project); err != nil {
		return err
	}
	h.State = "going"
	if err := a.saveHandoff(h); err != nil {
		return err
	}
	h.State = "next"
	return open(g, args, func() error { return a.saveHandoff(h) })
}

// first starts my next agent with what the one that stopped was asked and where it stopped.
func (h Handoff) first() ([]string, error) {
	return h.tells(h.By, fmt.Sprintf("herdctrl: %s stopped on this task, because it reached its usage limit. You go on with it in this folder, "+
		"where its work so far already is. Below is what it was asked and where it stopped. Read CLAUDE.md and AGENTS.md if they exist, "+
		"look at the changed files, then finish the task.", title(h.Agent)))
}

// again is how the agent that stopped goes on, with a message.
func (h Handoff) again(said string) ([]string, error) {
	if resume := about(h.Agent).resume; resume != nil {
		return append(resume(h.Agent, h.Session), said), nil
	}
	return h.tells(h.Agent, said+"\n\nBelow is what you were asked in the session before this one and where it stopped.")
}

// tells is how an agent starts with a message and what the session of this task was about.
func (h Handoff) tells(by, said string) ([]string, error) {
	s, err := findSession(h.Project, h.Session)
	if err != nil {
		return nil, err
	}
	files, err := changedFiles(at(h.Project))
	if err != nil {
		return nil, err
	}
	said += "\n\n" + render(s.redacted(), "", files, nil)
	return append(slices.Clone(about(by).tell), said), nil
}

func changedFiles(r repo) ([]string, error) {
	out, err := r.run(nil, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return nil, err
	}
	var files []string
	entries := strings.Split(string(out), "\x00")
	for i := 0; i < len(entries); i++ {
		e := entries[i]
		if len(e) < 4 {
			continue
		}
		files = append(files, e[3:])
		if e[0] == 'R' || e[0] == 'C' { // The old name follows.
			i++
		}
	}
	return files, nil
}
