package main

import (
	"context"
	"errors"
	"sync"
	"time"

	"herdctrl/internal/watch"
)

// The person's logins are on their cloud machine, and someone with a key for it could run a command there. So herdctrl asks
// Boat, whose computer it is, what ran. It has a key for only that, and only that machine, which the site gives once. After
// that the site is not in between, and cannot hide a line. What it says is in watch.

// boatAt leads to a pretend one in the tests.
func boatAt() string { return set("HERDCTRL_BOAT", watch.Boat) }

var looking sync.Mutex

// mayRun says whether there is something to ask about: with my key or a plan there, a machine is there. A link that is lost
// changes nothing for a month, because the site could have cut it, and my key for Boat is still good.
func (c Cloud) mayRun(seen watch.Seen, now time.Time) bool {
	if c.Session == "" {
		return now.Sub(seen.Last) < 30*24*time.Hour
	}
	return c.Key != "" || len(c.Plans) > 0 || seen.Sandbox != ""
}

func (a *app) lookAtMachine(now time.Time) error {
	if !looking.TryLock() {
		return nil
	}
	defer looking.Unlock()
	c, err := a.cloud()
	if err != nil || c.Machine {
		return err
	}
	var seen watch.Seen
	if err := a.read(machineFile, &seen); err != nil {
		return err
	}
	if !c.mayRun(seen, now) || !seen.Due(now) {
		return nil
	}
	ctx, stop := context.WithTimeout(context.Background(), time.Minute)
	defer stop()
	seen.Look(ctx, boatAt(), func() (key watch.Key, err error) {
		if err = c.call("GET", "/api/cloud/machine", nil, &key); err != nil {
			err = errors.New(capital(ended(explain(a.home, err))))
		}
		return key, err
	}, now)
	if seen.Exact != "" {
		explain(a.home, errors.New(seen.Exact))
	}
	if seen.Sandbox == "" && seen.Problem == "" && c.Key != "" {
		seen.Problem = "herdctrl.com says that you have no cloud machine, but this computer is linked to one. So nothing says what runs there."
	}
	cloudBusy.Lock()
	defer cloudBusy.Unlock()
	if c, err = a.cloud(); err != nil || c.Session == "" && c.Problem == "" { // The person unlinked it since.
		return err
	}
	return a.write(machineFile, seen)
}

// ran is missing while there is nothing to say: no machine, or no look yet.
func (a *app) ran(c Cloud, now time.Time) *watch.Report {
	var seen watch.Seen
	if err := a.read(machineFile, &seen); err != nil || !c.mayRun(seen, now) || seen.Sandbox == "" && seen.Problem == "" {
		return nil
	}
	r := seen.Report(now)
	return &r
}
