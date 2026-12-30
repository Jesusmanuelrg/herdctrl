package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"herdctrl/internal/check"
)

// Resting is what the provider of one of my plans said against it. herdctrl starts nothing on that plan until I say so,
// because a provider that is ignored can end an account that only had to rest.
type Resting struct {
	Why   check.Rest `json:",omitempty"` // empty once I said go on
	Since time.Time
	Told  bool `json:",omitempty"` // the cloud has it too, where the same account may be
}

// objection is what an agent answers when its provider says something against the account.
type objection struct{ check.Rest }

func (o objection) Error() string { return "its provider said something against the account" }

// against is what the provider of a plan said, here or on my cloud machine, or nothing.
func (a *app) against(plan string) check.Rest {
	if why := a.resting[plan].Why; why.Known() {
		return why
	}
	for _, p := range a.site.Plans {
		if p.Agent == plan && p.Rests.Known() {
			return p.Rests
		}
	}
	return ""
}

// rest stops everything of others on a plan. What the provider said before I last let it go on is over.
func (a *app) rest(plan string, why check.Rest, at time.Time) error {
	done, err := a.change()
	if err != nil {
		return err
	}
	defer done()
	if had := a.resting[plan]; had.Why != "" || !at.After(had.Since) {
		return nil
	}
	a.resting[plan] = Resting{Why: why, Since: at}
	return a.write(restsFile, a.resting)
}

// restIf rests a plan when an error of its agent says so.
func (a *app) restIf(plan string, err error) error {
	var o objection
	if !errors.As(err, &o) {
		return nil
	}
	return a.rest(plan, o.Rest, time.Now())
}

// letGoOn is my yes, for this computer and for the cloud.
func (a *app) letGoOn(plan string) error {
	if !isPlan(plan) {
		return sorry("this is not a plan of yours")
	}
	if slices.ContainsFunc(a.site.Plans, func(p CloudPlan) bool { return p.Agent == plan && p.Rests != "" }) {
		c, err := a.cloud()
		if err == nil {
			_, err = c.request("POST", "/api/agents/"+plan+"/go-on", struct{}{}, 1<<10, remoteLimit, remoteLimit)
		}
		if err == nil {
			err = a.changeCloud(c.Session, func(c *Cloud) {
				c.Plans = slices.Clone(c.Plans)
				for i := range c.Plans {
					if c.Plans[i].Agent == plan {
						c.Plans[i].Rests = ""
					}
				}
			})
		}
		if err != nil {
			return err
		}
	}
	done, err := a.change()
	if err != nil {
		return err
	}
	defer done()
	a.resting[plan] = Resting{Since: time.Now()}
	return a.write(restsFile, a.resting)
}

// shareRests tells the cloud which plans rest here. When I let one go on there, it goes on here too.
func (a *app) shareRests(c Cloud) error {
	var all error
	for plan, r := range a.resting {
		i := slices.IndexFunc(c.Plans, func(p CloudPlan) bool { return p.Agent == plan })
		if i < 0 || r.Why == "" {
			continue
		}
		rests := c.Plans[i].Rests != ""
		if !rests && !r.Told {
			_, err := c.request("POST", "/api/agents/"+plan+"/rest", map[string]check.Rest{"Why": r.Why}, 1<<10, remoteLimit, remoteLimit)
			all = errors.Join(all, err)
			continue
		}
		if rests == r.Told {
			continue
		}
		done, err := a.change()
		if err != nil {
			return err
		}
		if now := a.resting[plan]; now.Since.Equal(r.Since) {
			if now.Told = true; !rests {
				now = Resting{Since: time.Now()}
			}
			a.resting[plan] = now
			err = a.write(restsFile, a.resting)
		}
		done()
		all = errors.Join(all, err)
	}
	return all
}

// odd says why nobody's agent should do this task, or nothing. It is a net for what is plain to see. The sandbox is what
// holds, whatever a task says.
func (p *parcel) odd() check.Why {
	reply := ""
	if p.reply != nil {
		reply = p.reply.Text
	}
	id := digest([]byte(p.Title)) + digest([]byte(p.Message)) + digest(p.Patch) + digest([]byte(reply))
	if why, ok := judged.Load(id); ok {
		return why.(check.Why)
	}
	why := cmp.Or(check.Asks(p.Title), check.Asks(p.Message), check.Work(string(p.Patch)), check.Asks(reply))
	judged.Store(id, why)
	return why
}

// judged remembers what odd said, because a large patch can take many seconds and each look asks again.
var judged sync.Map

// busyThere says whether my cloud machine works with this plan now. herdctrl never uses one account in two places at once.
func (a *app) busyThere(plan string) bool {
	return !a.site.Machine && slices.ContainsFunc(a.site.Plans, func(p CloudPlan) bool { return p.Agent == plan && p.Busy })
}

// hold tells my cloud machine that this computer works with a plan for someone else now, or no longer. It is an error only
// when the machine does so already. Without an answer the task goes on, because my own computer is here.
func (a *app) hold(plan string, on bool) error {
	if !slices.ContainsFunc(a.site.Plans, func(p CloudPlan) bool { return p.Agent == plan && p.SignedIn }) || a.site.Machine {
		return nil
	}
	var got struct{ Here bool }
	answer, err := a.site.request("POST", "/api/agents/"+plan+"/busy", map[string]bool{"On": on}, 1<<10, remoteLimit, remoteLimit)
	if err == nil && json.Unmarshal(answer, &got) == nil && got.Here {
		return sorryf("your cloud machine works with this %s now. Try again when it is done", title(plan))
	}
	return nil
}

// ofAccount says whether this is about the account itself. The rest can be one request of mine, and no reason to rest.
func ofAccount(why check.Rest) bool {
	return slices.Contains([]check.Rest{check.OnHold, check.Organization, check.Terms, check.Verify}, why)
}

// objected looks for the same in the session of a task that I watch myself, because there the agent has the terminal. Codex
// keeps no such errors in its sessions, but shows them to me.
func objected(work, plan string, since time.Time) (check.Rest, bool) {
	for _, f := range sessionFiles(work, since) {
		if f.agent != plan || !f.filedAt(work) {
			continue
		}
		if s, _, err := f.read(work, true); err == nil && s.Against != "" && s.AgainstAt.After(since) {
			return s.Against, true
		}
	}
	return "", false
}

// nowhere leaves out where things are on this computer, and with it the name of its user. The names in the project stay.
func nowhere(text, work string) string {
	var out []string
	for _, dir := range []struct{ path, inside, itself string }{{work, "", "."}, {userHome(), "~/", "~"}} {
		if strings.Count(filepath.ToSlash(dir.path), "/") < 2 {
			continue
		}
		real, err := filepath.EvalSymlinks(dir.path)
		if err != nil {
			real = dir.path
		}
		sep := string(filepath.Separator)
		out = append(out, real+sep, dir.inside, real, dir.itself, dir.path+sep, dir.inside, dir.path, dir.itself)
	}
	return strings.NewReplacer(out...).Replace(text)
}
