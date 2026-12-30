package main

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"sync"
)

type parcel struct {
	Task
	person                     Person
	by                         carrier
	project                    string // the key of the one it lies in
	tip                        string // its version, which only its carrier understands
	elsewhere                  bool   // another computer of mine, or this one before it was linked anew, claimed it
	rawTask, rawClaim, rawBack []byte
	rawQuestion, rawReply      []byte
	rawSaved                   []byte
	claim                      *Claim
	back                       *Result
	question                   *Question
	reply                      *Reply
	saved                      *Result // what is done so far, while there is no result
}

// asks says whether the taker's agent waits for the sender's reply.
func (p parcel) asks() bool {
	return p.question != nil && p.reply == nil && p.back == nil && !p.declined()
}

func (p parcel) declined() bool { return p.claim != nil && p.claim.Declined }

// takenBack says whether the sender ended this task with what was saved.
func (p parcel) takenBack() bool { return p.back != nil && p.back.Kind == "saved" }

// done is what a task has come to: its result, or else the last save, with the file that holds it.
func (p *parcel) done() (*Result, []byte) {
	if p.back != nil {
		return p.back, p.rawBack
	}
	return p.saved, p.rawSaved
}

// unopened remembers the boxes that none of my people could open, so that junk on a remote costs one look.
var unopened sync.Map

// opened opens what one carrier has for parcels, or nothing when it cannot read all of it.
func (a *app) opened(project string, c cargo, sentByMe bool) ([]parcel, error) {
	seen := fmt.Sprint(sentByMe, project)
	for _, p := range a.people {
		seen += "\x00" + p.Key + fmt.Sprint(a.worksWith(p, project)) + digest(bytes.Join(a.peers[p.Key].Secrets, nil))
	}
	closed, open := map[string]string{}, map[string]string{}
	for name, tip := range c.versions {
		if _, junk := unopened.Load(name + tip + seen); taskName.MatchString(name) && !junk {
			closed[name] = tip
		}
	}
	var out []parcel
	at := map[string]int{} // in out, by the name of the box
	err := c.by.read(closed, []string{"task"}, func(name, _ string, raw []byte) {
		tip := closed[name]
		for _, person := range a.people {
			// A task from someone I do not work with in this project is not for me.
			if !sentByMe && !a.worksWith(person, project) {
				continue
			}
			from, to := person.Key, a.key
			if sentByMe {
				from, to = to, from
			}
			p := parcel{person: person, by: c.by, project: project, tip: tip, elsewhere: c.elsewhere[name] && !sentByMe, rawTask: raw}
			if !a.open(raw, person.Key, &p.Task, Header{Kind: "task", ID: name, From: from, To: to}) || !commitID.MatchString(p.Base) ||
				len(p.Title) > 1<<10 || !usual(p.Withheld, p.Message) {
				continue
			}
			if made, err := a.taskID(p.Task); sentByMe && (err != nil || made != name) {
				continue
			}
			open[name], at[name] = tip, len(out)
			out = append(out, p)
		}
		if _, ok := open[name]; !ok {
			unopened.Store(name+tip+seen, true)
		}
	})
	if err == nil {
		err = c.by.read(open, kinds[1:], func(name, kind string, raw []byte) {
			a.fill(&out[at[name]], kind, raw)
		})
	}
	if err != nil {
		return nil, err
	}
	for i := range out {
		if p := &out[i]; p.reply != nil && (p.question == nil || p.reply.Of != digest(p.rawQuestion)) {
			p.reply = nil
		}
	}
	return out, nil
}

// fill adds a file of its box to a parcel, when the right person sealed it for the other one.
func (a *app) fill(p *parcel, kind string, raw []byte) {
	want := Header{Kind: kind, ID: p.ID, From: p.To, To: p.From}
	var claim Claim
	var back, saved Result
	var question Question
	var reply Reply
	switch kind {
	case "claim":
		if p.rawClaim = raw; a.open(raw, p.person.Key, &claim, want) {
			p.claim = &claim
		}
	case "result":
		asSaved := want // The sender took the task back with what was done.
		asSaved.Kind = "saved"
		if p.rawBack = raw; (a.open(raw, p.person.Key, &back, want) || a.open(raw, p.person.Key, &back, asSaved)) && usual(back.Withheld, back.Summary, back.Note) {
			p.back = &back
		}
	case "saved":
		if p.rawSaved = raw; a.open(raw, p.person.Key, &saved, want) && usual(saved.Withheld, saved.Summary, saved.Note) {
			p.saved = &saved
		}
	case "question":
		if p.rawQuestion = raw; a.open(raw, p.person.Key, &question, want) && usual(nil, question.Text) {
			p.question = &question
		}
	case "reply":
		want.From, want.To = p.From, p.To
		if p.rawReply = raw; a.open(raw, p.person.Key, &reply, want) && usual(nil, reply.Text) {
			p.reply = &reply
		}
	}
}

// usual says whether texts are about as long as herdctrl makes them. The page asks for them every few seconds, and alerts
// and my own agent get them too.
func usual(withheld []Withheld, texts ...string) bool {
	return !slices.ContainsFunc(texts, func(text string) bool { return len(text) > 4*messageLimit }) &&
		!slices.ContainsFunc(withheld, func(w Withheld) bool { return len(w.Path)+len(w.Reason) > 16<<10 })
}

// files is what is in an open box.
func (p *parcel) files() map[string][]byte {
	files := map[string][]byte{"task": p.rawTask}
	if p.claim != nil {
		files["claim"] = p.rawClaim
	}
	if p.question != nil {
		files["question"] = p.rawQuestion
	}
	if p.reply != nil {
		files["reply"] = p.rawReply
	}
	if p.saved != nil {
		files["saved"] = p.rawSaved
	}
	return files
}

func (a *app) find(project, id string, mine bool) (r repo, p *parcel, err error) {
	if !taskName.MatchString(id) {
		err = sorryf("%q is not a task", id)
		return
	}
	if r, err = a.checkout(project); err != nil {
		return
	}
	all, silent := a.gather(r, mine)
	if p, err = choose(all, id, "", nil); err != nil && silent != nil {
		err = silent
	}
	return r, p, err
}

// put changes the box of a task that I took. When the sender only answered a question since I read it, or an earlier change
// arrived without telling me, it tries once more.
func (a *app) put(p *parcel, do string, files map[string][]byte) error {
	for again := false; ; again = true {
		before := p.tip
		made, err := p.by.change(p, do, files)
		if err == nil {
			p.tip = made
			return nil
		}
		look := a.lookAgain(p, made)
		switch {
		case isOver(look):
			return errors.Join(look, err)
		case look == nil && p.tip == made:
			return nil
		case look != nil || again || p.tip == before:
			return err
		}
	}
}

// lookAgain brings p up to date with its box, where made is the version that I last tried to make. It says
// when the task is no longer mine.
func (a *app) lookAgain(p *parcel, made string) error {
	box, err := p.by.now(p.ID)
	if err != nil {
		return err
	}
	tip := box.versions[p.ID]
	if tip == "" {
		return errTakenBack
	} else if tip == made || tip == p.tip {
		p.tip = tip
		return nil
	}
	all, err := a.parcels(p.project, []cargo{box}, false)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(all, func(now parcel) bool { return bytes.Equal(now.rawTask, p.rawTask) })
	switch {
	case i < 0:
		return errTakenBack
	case all[i].declined():
		return errGivenBack
	case all[i].takenBack() && !bytes.Equal(all[i].rawBack, p.rawBack):
		return errTakenBack
	case a.others(&all[i]):
		return errHeld
	case !bytes.Equal(all[i].rawClaim, p.rawClaim) || !bytes.Equal(all[i].rawBack, p.rawBack):
		return errTakenBack
	}
	*p = all[i]
	return nil
}
