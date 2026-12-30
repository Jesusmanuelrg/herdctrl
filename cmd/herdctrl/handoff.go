package main

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"
)

// Handoff remembers which session a task came from, so the session can go on from the result. When By is set, my own agent By
// went on and no teammate. That can be the agent that stopped, after its limit reset.
type Handoff struct {
	ID, Project, Agent, Session, Title, To, By string
	Sent, Resets                               time.Time
	State                                      string // "sending", "asked", "withdrawn", "kept", "applied", "closed", or for By "next", "going" and "resumed" with a result
	Tip                                        string // the version of its box that State "kept" or "applied" is about
	Note                                       string
	Answers                                    string   // what the taker's agent asked me, and my replies
	Risky                                      []string // files that can run programs, the reason a result was kept
	Doubt                                      string   `json:",omitempty"` // who may have made it, another reason
	Line                                       bool     `json:",omitempty"` // it went through the cloud, and not through git
}

var taskName = regexp.MustCompile(`^[0-9a-f]{16}$`)

// open says whether a task of mine is with a teammate, or its result waits for me.
func (h Handoff) open() bool {
	return h.By == "" && slices.Contains([]string{"sending", "asked", "kept"}, h.State)
}

func (h Handoff) row(project string) MyTask {
	return MyTask{ID: h.ID, Project: project, Agent: h.Agent, Session: h.Session, Title: h.Title, Next: h.By, State: h.State, At: h.Sent, Resets: h.Resets}
}

func (a *app) handoffs() ([]Handoff, error) {
	list, err := readAll[Handoff](a, handoffsDir)
	slices.SortFunc(list, func(x, y Handoff) int { return y.Sent.Compare(x.Sent) })
	return list, err
}

func (a *app) handoff(id string) (Handoff, error) {
	var h Handoff
	if !taskName.MatchString(id) {
		return h, sorryf("%q is not a task", id)
	}
	err := a.read(record(handoffsDir, id), &h)
	if err == nil && h.ID == "" {
		err = sorryf("no task %s was sent from this computer", id)
	}
	return h, err
}

func (a *app) saveHandoff(h Handoff) error {
	return a.write(record(handoffsDir, h.ID), h)
}

// only lets one window at a time work on a task, because its agent needs the folder and the session for itself.
func (a *app) only(id string) (done func(), err error) {
	if !taskName.MatchString(id) {
		return nil, sorryf("%q is not a task", id)
	}
	path := filepath.Join(a.home, runningDir, id)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	file, err := lockFile(path, 0, 0)
	if errors.Is(err, errLocked) {
		return nil, sorry("this task is already open in another window")
	} else if err != nil {
		return nil, err
	}
	return func() { file.Close() }, nil
}

// next is who gets this session by itself: of those who work with me in this project, may get it and were not asked since
// then, the one the line advises, or else the first in my list.
func (a *app) next(handoffs []Handoff, session, agent string, since time.Time, project string) (Person, bool) {
	var able []Person
	for _, p := range a.people {
		asked := slices.ContainsFunc(handoffs, func(h Handoff) bool { return h.Session == session && h.To == p.Key && h.Sent.After(since) })
		if !p.Rule.Skip && !asked && !a.again(p) && a.worksWith(p, project) && a.friendBarred(p, project) == "" {
			able = append(able, p)
		}
	}
	if len(able) == 0 {
		return Person{}, false
	}
	return a.advised(able, project, agent)[0], true
}

// passOn sends a session by itself. When it was with someone else, before takes it back from them.
func (a *app) passOn(dir, session string, to Person, t *MyTask, before func() error) error {
	// A look can take a while. The person may have changed their mind since it began.
	now, err := load(true)
	if err != nil {
		return err
	}
	if now.settings.WhenOut != "send" || !slices.ContainsFunc(now.people, func(p Person) bool { return p.Key == to.Key && !p.Rule.Skip }) {
		return nil
	}
	if before != nil {
		if err := before(); err != nil {
			return err
		}
	}
	o, err := now.prepare(passing{dir: dir, to: to.Name, session: session})
	if err == nil {
		err = a.send(o)
	}
	if err == nil {
		t.ID, t.Person, t.State, t.At = o.ID, to.Name, "asked", time.Now()
	}
	return err
}

// finish hides a task that is over. A result that stayed on the remote goes too, because a local branch has it. A
// newer one does not.
func (a *app) finish(id string) error {
	h, err := a.handoff(id)
	if err != nil {
		return err
	}
	if !slices.Contains([]string{"applied", "kept", "next", "going"}, h.State) {
		return sorry("this task is not over yet")
	}
	if h.State == "kept" {
		r, err := a.checkout(h.Project)
		if err != nil {
			return err
		}
		found, err := a.lies(h, r)
		if tip, ok := found.versions[id]; err == nil && ok {
			if tip != h.Tip {
				return sorry("a newer result has arrived. Bring it back first")
			}
			err = found.by.drop(id, tip)
		}
		if err != nil {
			return err
		}
	}
	h.State = "closed"
	return a.saveHandoff(h)
}
