package main

import (
	"errors"
	"slices"
	"time"

	"herdctrl/internal/pact"
)

// carrier is what takes boxes from one computer to another, such as the project's remote. A box stays with its carrier until
// it is over, and nothing outside a carrier needs to know which one it is.
type carrier interface {
	// now finds one box as it is at this moment. It gives none when the box is gone.
	now(id string) (cargo, error)
	// read gives these files of the boxes to use, by the name of the box. A file that is missing or too large is left out.
	read(versions map[string]string, kinds []string, use func(name, kind string, data []byte)) error
	// change makes one of the changes in keeps, with only the files that are new. It fails when the box has changed since p
	// was read, so two people can never both change a task. The version comes with an error too, because the change can have
	// arrived without telling me.
	change(p *parcel, do string, files map[string][]byte) (tip string, err error)
	// drop deletes a box that is still at tip. One that is gone already is fine.
	drop(id, tip string) error
	// cloud says whether this is the line, which goes through the cloud and can tell my computers apart.
	cloud() bool
	// within gives a carrier that gives up after limit and asks the person nothing.
	within(limit time.Duration) carrier
}

// cargo is the boxes that one carrier has, each name with its version. Only the carrier knows what a version means.
type cargo struct {
	by       carrier
	versions map[string]string
	// The boxes that another computer of mine works on. Git cannot tell my computers apart.
	elsewhere map[string]bool
}

// kinds are the files that a box can hold, the task first.
var kinds = []string{"task", "claim", "saved", "question", "reply", "result"}

var errTooLarge = sorry("this is too large for herdctrl to send")

func maySend(data []byte) error {
	if len(data) > pact.MostFile {
		return sorryf("the changes are too large to send, %d MB of at most %d. Push what is ready, or leave out large files", len(data)>>20, pact.MostFile>>20)
	}
	return nil
}

// keeps says which files stay in a box with each change. The others go.
var keeps = map[string][]string{
	"send":     nil,
	"claim":    {"task", "saved"},
	"save":     {"task", "claim", "question", "reply", "saved"},
	"ask":      {"task", "claim", "saved"},
	"reply":    {"task", "claim", "question", "saved"},
	"finish":   {"task", "claim"},
	"takeover": {"task", "claim"},
}

// brings are the files that are new in the box after a change that was made with these.
func (p *parcel) brings(do string, files map[string][]byte) map[string][]byte {
	if do == "takeover" { // The save becomes the result.
		return map[string][]byte{"result": p.rawSaved}
	}
	return files
}

// parcels opens every box that a connected person and I exchanged, newest first: the tasks I sent, or the
// tasks sent to me in a project where I work with their sender. Anything else is ignored. A carrier that fails does not hide
// what the others have.
func (a *app) parcels(project string, from []cargo, sentByMe bool) (all []parcel, err error) {
	var problems []error
	for _, c := range from {
		some, err := a.opened(project, c, sentByMe)
		all, problems = append(all, some...), append(problems, err)
	}
	slices.SortFunc(all, func(x, y parcel) int { return y.Sent.Compare(x.Sent) })
	return all, errors.Join(problems...)
}

// gather finds the tasks in a project with every carrier. What could be found is there also with an error.
func (a *app) gather(r repo, sentByMe bool) (all []parcel, err error) {
	var boxes map[string]string
	silent := r.answers()
	if silent == nil {
		if boxes, silent = r.boxes(0); silent == nil {
			silent = a.hearOver(r, boxes)
		}
	}
	online := a.lookOnLine()
	all, err = a.parcels(r.project().key(), online.carriers(r, boxes), sentByMe)
	return all, errors.Join(silent, online.away, err)
}

// lies gives the boxes among which that of a task I passed on is, while it is open.
func (a *app) lies(h Handoff, r repo) (cargo, error) {
	if !h.Line {
		found, err := r.boxes(0)
		return cargo{by: r, versions: found}, err
	}
	online := a.lookOnLine()
	if found := online.in(r.project()); online.sure() && len(found) > 0 {
		return found[0], nil
	}
	return cargo{}, errors.Join(sorry("this task went through herdctrl.com, so it has to wait until that answers. It stays as it is"), online.away)
}

// carry chooses who takes a new task to its person: the line when it reaches them, and else git. A task that is on its way
// already stays where it is.
func (a *app) carry(o outgoing) (by carrier, sent bool, err error) {
	boxes, err := o.r.boxes(0)
	if err != nil {
		return nil, false, err
	}
	project := o.r.project()
	if boxes[o.ID] != "" {
		return o.r, true, nil
	}
	if err := a.hearOver(o.r, boxes); err != nil {
		return nil, false, err
	}
	if i := slices.IndexFunc(a.people, func(p Person) bool { return p.Key == o.To }); i >= 0 && a.held(a.people[i]) {
		return nil, false, a.stopped(a.people[i])
	}
	online := a.lookOnLine()
	found := online.in(project)
	if len(found) > 0 && found[0].versions[o.ID] != "" {
		return found[0].by, true, nil
	}
	// Each task is written down before it goes, so without a note the line does not have it.
	if h, _ := a.handoff(o.ID); h.Line && h.State != "withdrawn" && !online.sure() {
		return nil, false, errors.Join(sorry("this task went through herdctrl.com before, so it has to wait until that answers. It stays as it is"), online.away)
	}
	if online.reaches(project, o.To) {
		return found[0].by, false, nil
	}
	return o.r, false, nil
}
