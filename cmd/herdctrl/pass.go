package main

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"herdctrl/internal/check"
)

type outgoing struct {
	Task
	r       repo
	person  Person
	by      carrier
	session Session
	sent    bool
}

func (a *app) person(name string) (*Person, error) {
	i := slices.IndexFunc(a.people, func(p Person) bool { return p.Name == name })
	if i < 0 {
		names := []string{}
		for _, p := range a.people {
			names = append(names, p.Name)
		}
		return nil, sorryf("say which person. You are connected to %s and not to %q. herdctrl invite connects someone", cmp.Or(strings.Join(names, ", "), "nobody"), name)
	}
	return &a.people[i], nil
}

// passing is what I want to pass on, from the checkout in dir.
type passing struct {
	dir, to, session, note string
	include                paths
	once                   bool // to someone who does not work with me in this project
}

func (a *app) prepare(w passing) (outgoing, error) {
	var o outgoing
	to, err := a.person(w.to)
	if err != nil {
		return o, err
	}
	o.person = *to
	if o.r, err = a.checkout(w.dir); err != nil {
		return o, err
	}
	if err := a.mayShare(o.person, o.r.project()); err != nil && !(w.once && o.r.project().key() != "") {
		return o, err
	}
	if a.friendBarred(o.person, o.r.project().key()) != "" { // By what the app knows. They may have joined since it asked last.
		if o.person, err = a.askAbout(o.person); err != nil {
			return o, err
		}
		if no := a.friendBarred(o.person, o.r.project().key()); no != "" {
			return o, sorry(no)
		}
	}
	if o.session, err = findSession(o.r.top, w.session); err != nil {
		return o, err
	}
	o.Task = Task{Header: Header{Kind: "task", From: a.key, To: o.person.Key}}
	if o.Base, err = o.r.base(); err != nil {
		return o, err
	}
	files, err := o.pack(o.r, w.include, a.mine())
	if err != nil {
		return o, err
	}
	o.session = o.session.redacted()
	o.Title, o.Model = hideMine(o.session.Title, a.mine()), o.session.Model
	o.Message = hideMine(known(render(o.session, redact(clean(w.note)), files, o.Withheld)), a.mine())
	if o.ID, err = a.taskID(o.Task); err != nil {
		return o, err
	}
	o.by, o.sent, err = a.carry(o)
	return o, err
}

// send gives the task to its carrier. It is written down first, because herdctrl can end at any moment and a task that
// a teammate can see must never be unknown here.
func (a *app) send(o outgoing) error {
	if h, err := a.handoff(o.ID); err == nil && o.sent && h.State != "sending" {
		return nil
	}
	o.Sent = time.Now().UTC()
	h := Handoff{ID: o.ID, Project: o.r.top, Agent: o.session.Agent, Session: o.session.ID, Title: o.Title, To: o.person.Key,
		Sent: o.Sent, State: "sending", Line: o.by.cloud()}
	if o.session.Stop != nil {
		h.Resets = o.session.Stop.Resets
	}
	if err := a.saveHandoff(h); err != nil {
		return err
	}
	if !o.sent {
		sealed, err := a.seal(o.Task, o.person.Key)
		if err == nil {
			_, err = o.by.change(&parcel{Task: o.Task}, "send", map[string][]byte{"task": sealed})
		}
		if errors.Is(err, errUnsure) { // The next look finds out.
			return errors.Join(sorry("herdctrl cannot tell yet whether the task went. It shows the task as soon as it knows that it did"), err)
		} else if err != nil {
			return as(check.NotSent, errors.Join(sorry("the task was not sent"), err, os.Remove(filepath.Join(a.home, record(handoffsDir, o.ID)))))
		}
	}
	h.State = "asked"
	return a.saveHandoff(h)
}

// anyone picks who gets a session when I name nobody, by the same rules as when it goes by itself.
func (a *app) anyone(sessionID string) (string, error) {
	r, err := a.checkout(".")
	if err != nil {
		return "", err
	}
	s, err := findSession(r.top, sessionID)
	if err != nil {
		return "", err
	}
	handoffs, err := a.handoffs()
	if err != nil {
		return "", err
	}
	for _, h := range handoffs {
		if h.Session == s.ID && h.By == "" && (h.State == "asked" || h.State == "sending") {
			return "", sorryf("you already passed this on. herdctrl tasks shows how it goes, and herdctrl withdraw %s takes it back", h.ID)
		}
	}
	p, ok := a.next(handoffs, s.ID, s.Agent, time.Now().Add(-lookBack), r.project().key())
	if !ok { // Everyone was asked before, and nobody has it now.
		p, ok = a.next(handoffs, s.ID, s.Agent, time.Now(), r.project().key())
	}
	if !ok {
		return "", sorry("your rules leave nobody to ask in this project. Name someone: herdctrl pass <name> --once")
	}
	return p.Name, nil
}

func (a *app) pass(w passing) error {
	if w.to == "" {
		var err error
		if w.to, err = a.anyone(w.session); err != nil {
			return err
		}
	}
	o, err := a.prepare(w)
	if err != nil {
		return err
	}
	if o.sent {
		fmt.Printf("Already sent to %s as %s. Nothing changed since then.\n", w.to, o.ID)
		return a.send(o)
	}
	fmt.Printf("%s\n\nThis is the %s session %s, last used %s.\n%s gets the message above and the code changes of the listed files, sealed.\n",
		o.Message, o.session.Agent, o.session.ID, when(o.session.Last), w.to)
	if !a.ask("Send this to "+w.to+"?", o.Patch) {
		fmt.Println("Nothing was sent.")
		return nil
	}
	if err := a.send(o); err != nil {
		return err
	}
	fmt.Printf("Sent as %s. %s can now run, in their checkout of this project: herdctrl take\n", o.ID, w.to)
	if w.once && !a.worksWith(o.person, o.r.project().key()) {
		fmt.Printf("%s sees it only if they still work with you in this project.\n", w.to)
	}
	if !slices.Contains(a.settings.Projects, o.r.top) {
		fmt.Println("herdctrl does not watch this project, so run herdctrl back here to get the result.")
	}
	return nil
}

// withdraw takes a task back. A result that its taker sends later is refused, because the box is gone.
// With seen, it does so only while the box is still at that version. It says when a save goes with it.
func (a *app) withdraw(id, seen string) (said string, err error) {
	h, err := a.handoff(id)
	if err != nil {
		return "", err
	}
	r, err := a.checkout(h.Project)
	if err != nil {
		return "", err
	}
	found, err := a.lies(h, r)
	if err != nil {
		return "", err
	}
	if tip, ok := found.versions[id]; ok {
		mine, err := a.parcels(r.project().key(), []cargo{found}, true)
		if err != nil {
			return "", err
		}
		for _, p := range mine {
			if p.ID == id && p.back != nil {
				return "", sorry("the result has already arrived, so there is nothing to take back")
			} else if p.ID == id && p.saved != nil {
				said = fmt.Sprintf("Taken back without what %s had done. The save from %s is gone from the remote, and their copy stays with them.", p.person.Name, when(p.saved.Sent))
			}
		}
		if err := found.by.drop(id, cmp.Or(seen, tip)); err != nil {
			return "", errors.Join(sorry("it changed just now. Look again before you take it back"), err)
		}
	}
	h.State = "withdrawn"
	return said, a.saveHandoff(h)
}

func (t *Task) pack(r repo, include, mine []string) (files []string, err error) {
	s, done, err := r.scratch(false)
	if err != nil {
		return nil, err
	}
	defer done()
	left, err := s.stage("")
	if err != nil {
		return nil, err
	}
	t.Patch, files, t.Withheld, err = s.pack(t.Base, include, mine)
	t.Withheld = append(t.Withheld, left...)
	return files, err
}
