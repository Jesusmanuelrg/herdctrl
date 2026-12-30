package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"herdctrl/internal/check"
)

const (
	answerWithin = 30 * time.Minute // then the next person is asked, when tasks go by themselves
	freshStop    = time.Hour
	freshReset   = 12 * time.Hour // how long after it a session still goes on by itself
	lookBack     = 8 * 24 * time.Hour
	askAgain     = 5 * time.Minute // a remote that did not answer
)

// View is everything the app shows. The watcher builds a new one each time it looks.
type View struct {
	Name      string
	Login     string // my name on GitHub, when I signed in or git knows it
	SignedIn  bool
	Again     bool `json:",omitempty"` // I signed in once, and nobody can check it any more, so I do it again
	Agents    []AgentView
	Requests  []Request
	resumed   []MyTask // sessions that went on with a result. The person is done with these tasks, so they are not shown
	Tasks     []MyTask
	People    []PersonView
	Settings  Settings
	Projects  []Project
	Invites   []InviteView
	Asks      []Ask
	Alerts    []Alert
	Checked   time.Time
	Looking   bool `json:",omitempty"` // the first look goes on, so here is only what this computer knows by itself
	Problem   string
	Details   string `json:",omitempty"` // exactly what went wrong lately, for the person to copy
	Away      bool   // herdctrl's line can't be reached, so what goes over it waits
	Skill     bool   // my agents know herdctrl
	Cloud     *CloudView
	Firms     []Firm // companies that I work for
	Adding    *Adding
	SigningIn *SigningIn
	Computers []Computer `json:",omitempty"` // mine, this one too
	Newcomer  *Newcomer  `json:",omitempty"` // a computer that asks to be one of mine
	Joining   *JoinView  `json:",omitempty"` // this one asks that itself
	Before    []string   `json:",omitempty"` // whom only this one knew before it joined my others. I connect with them again
	Version   string
	Updates   bool    // herdctrl can update itself here
	Update    *Update `json:",omitempty"`
}

type AgentView struct {
	Usage
	Plan
	Shown          string // Title with what I bought, such as Claude Max
	Title, Problem string
	Out            bool   // nobody is signed in there
	Looking        bool   `json:",omitempty"` // it has not said yet how much is left
	Lends          bool   `json:",omitempty"` // its maker lets it run a teammate's task
	SignsIn        bool   `json:",omitempty"` // herdctrl can start its sign-in. The others sign in in a window of their own
	Said, Do       string // what its provider said against it, and what I can do now. It rests until I say go on
	since          time.Time
	alone          string // why it starts nothing by itself
}

// Request is a task that someone sent to me.
type Request struct {
	ID, Project, Person, Title string
	Agent                      string // mine that would run it
	Sent                       time.Time
	State                      string // "new", "taken", "running" by itself, "asking" or "sent"
	Note                       string // what its agent asked, or why one does not go on by itself
	Odd                        bool   `json:",omitempty"` // the Note is about the task itself
	Half                       bool   `json:",omitempty"` // it went back before it was finished
	Elsewhere                  bool   `json:",omitempty"` // another computer of mine has it. My cloud machine leaves it alone by this
	Left, Used                 float64
	may, auto                  bool // whether this person's tasks may start by themselves, and this one can now
}

// MyTask is a session of mine that stopped, or a task I passed on. Next is my own agent that goes on with it
// ("next" before it started, "going" after), or that could go on with a stopped one.
type MyTask struct {
	ID, Project, Agent, Session, Title, Person, Next string
	State                                            string // "stopped", "next", "going", "asked", "declined", "taken", "asking", "back", "kept" or "applied"
	At, Resets                                       time.Time
	Ready                                            bool // the limit has reset
	Note                                             string
	Odd                                              bool   // nobody's agent does it, and the Note says why
	Saved                                            bool   // what is done so far is in the box, or came back unfinished, with State "back" or "applied"
	Progress                                         string // when it was last saved
	Seen                                             string // names the question in Note
	No                                               *Use   // a plan of mine that is not allowed to go on with it
	tip                                              string // of its box in this look
	unknown                                          bool   // its carrier gave no answer
}

type PersonView struct {
	Person
	Used  map[string]float64 // per agent of mine, since its last reset
	Again bool               `json:",omitempty"` // we have to connect again before anything goes between us
}

type Alert struct{ ID, Title, Body string }

// watcher keeps what is slow to read again. Only its own loop and the app's actions use it, one at a time.
type watcher struct {
	kinds    map[string]string // of owners on GitHub
	usage    map[string]AgentView
	measured time.Time
	learn    func(*app) error // writes down whose plans the last measure found
	learned  []string         // the projects when it did
	answers  func(AgentView)  // shows what one agent said before the others have
	sessions map[string]seenSession
	silent   map[string]silence // by project
	kept     map[string]kept    // by project
	login    *string
	auto     autopilot
	files    []sessionFile        // the recent sessions of every project, listed once in each look
	against  map[string]Resting   // by plan, what its provider said last in a session of mine
	left     map[string]time.Time // by task, since when this computer leaves it to another one of mine
}

// kept is what a remote last answered. With many projects, one where nobody works with me is asked less often.
type kept struct {
	at    time.Time
	boxes map[string]string
}

const (
	manyProjects = 12
	askLonely    = 10 * time.Minute
)

type silence struct {
	until time.Time
	got   reading      // the look that got no answer
	again chan reading // the remote asked again, after until
}

// reading is what a look learns from a project's checkout and remote. Err is from the checkout when r is
// empty, else from the remote.
type reading struct {
	r     repo
	boxes map[string]string
	err   error
}

func (a *app) readProject(path string, limit time.Duration) (got reading) {
	if got.r, got.err = a.checkout(path); got.err == nil {
		got.boxes, got.err = got.r.boxes(limit)
	}
	return got
}

// expects says whether something can arrive in the project with this key: a task, or an answer to an invitation.
func (a *app) expects(key string, invites []Invite) bool {
	return slices.ContainsFunc(a.people, func(p Person) bool { return a.worksWith(p, key) }) ||
		slices.ContainsFunc(invites, func(i Invite) bool { return i.open(time.Now()) && inPlace(i.Place, key) })
}

type seenSession struct {
	changed time.Time
	session Session
	mine    bool
}

// atOnce is the view until the first look is done, which waits for the agents and the remotes. The page can start with it.
func (a *app) atOnce() (View, error) {
	v := View{Looking: true, Version: version, Updates: updates(), Projects: make([]Project, len(a.settings.Projects))}
	for _, g := range installed() {
		v.Agents = append(v.Agents, g.looking())
	}
	each(a.settings.Projects, func(i int, path string) {
		if r, err := a.checkout(path); err == nil {
			v.Projects[i] = r.project()
		}
		v.Projects[i].Path, v.Projects[i].Name = path, filepath.Base(path)
	})
	return v, v.refresh()
}

func (g agent) view(u Usage) AgentView {
	u.Agent = g.name
	return AgentView{Usage: u, Title: g.title(), Lends: lends(g.name), SignsIn: signsIn(g.name)}
}

// looking is an agent that has yet to say how much is left.
func (g agent) looking() AgentView {
	v := g.view(Usage{})
	v.Looking = true
	return v
}

// look reads the sessions, the usage and the remotes, does what the settings allow without asking, and
// reports what it found. The rest of the view comes from refresh.
func (w *watcher) look(now time.Time, measure bool) (View, error) {
	a, err := load(true)
	if err != nil {
		return View{}, err
	}
	if w.login == nil {
		name := gitLogin()
		w.login = &name
	}
	v := View{Login: *w.login, Settings: a.settings, Checked: now, Version: version, Updates: updates()}
	// The agents and the remotes are asked all at once, so the look takes as long as the slowest of them.
	var asked sync.WaitGroup
	if measure || now.Sub(w.measured) > 10*time.Minute {
		asked.Go(func() { w.learn = w.measure(a) })
		w.measured, w.learned = now, nil
	}
	if a.github.Login != "" {
		asked.Go(func() { w.findKinds(a) })
	}
	var online lineLook
	asked.Go(func() { online = a.lookOnLine() })
	reads := make([]reading, len(a.settings.Projects))
	invites, err := a.invites()
	if err != nil {
		return v, err
	}
	var ask []int
	for i, path := range a.settings.Projects {
		quiet, ok := w.silent[path]
		if !ok {
			ask = append(ask, i)
			continue
		}
		select {
		case reads[i] = <-quiet.again:
			delete(w.silent, path)
		default:
			// A remote that did not answer is asked again without a look waiting for it. A later look uses the answer.
			if quiet.again == nil && now.After(quiet.until) {
				quiet.again = make(chan reading, 1)
				go func() { quiet.again <- a.readProject(path, 0) }()
				w.silent[path] = quiet
			}
			reads[i] = quiet.got
		}
	}
	fresh := make([]bool, len(reads))
	each(ask, func(_, i int) {
		path := a.settings.Projects[i]
		if had, ok := w.kept[path]; ok && !measure && len(reads) > manyProjects && now.Sub(had.at) < askLonely && len(had.boxes) == 0 {
			if r, err := a.checkout(path); err == nil && !a.expects(r.project().key(), invites) {
				reads[i] = reading{r: r, boxes: had.boxes}
				return
			}
		}
		reads[i], fresh[i] = a.readProject(path, remoteLimit), true
	})
	asked.Wait()
	if w.learn != nil && (w.learned == nil || !slices.Equal(w.learned, a.settings.Projects)) { // The owner of a new project may be who pays.
		if mine, err := load(true); err == nil && w.learn(mine) == nil { // Apart, because a goes on with what it read above.
			w.learned = append([]string{}, a.settings.Projects...)
			a.plans, a.site, a.resting = mine.plans, mine.site, mine.resting
		}
	}
	had := w.kept
	w.kept = map[string]kept{}
	for i, path := range a.settings.Projects {
		if fresh[i] && reads[i].err == nil {
			w.kept[path] = kept{now, reads[i].boxes}
		} else if k, ok := had[path]; ok {
			w.kept[path] = k
		}
	}
	for i, path := range a.settings.Projects {
		if _, ok := w.silent[path]; !ok && errors.Is(reads[i].err, context.DeadlineExceeded) {
			if w.silent == nil {
				w.silent = map[string]silence{}
			}
			w.silent[path] = silence{until: now.Add(askAgain), got: reads[i]}
		}
	}
	for _, g := range installed() {
		said, ok := w.usage[g.name]
		if !ok { // installed since the last measure
			said = g.looking()
		}
		v.Agents = append(v.Agents, said)
	}
	loans, err := a.loans()
	if err != nil {
		return v, err
	}
	handoffs, err := a.handoffs()
	if err != nil {
		return v, err
	}
	for _, p := range a.people {
		shown := PersonView{Person: p, Used: map[string]float64{}}
		for _, plan := range a.settings.Order {
			for _, l := range loans {
				if l.Person == p.Key && l.Resets.After(now) && l.of(a.whoseUsage(plan, Usage{})) {
					shown.Used[plan] += l.Used
				}
			}
		}
		v.People = append(v.People, shown)
	}
	v.Away = online.away != nil
	if v.Away {
		explain(a.home, online.away)
	}
	if v.Away && (len(online.Boxes) > 0 || slices.ContainsFunc(handoffs, func(h Handoff) bool { return h.Line && h.State == "asked" })) {
		v.Problem = "herdctrl.com can't be reached. Tasks that went through it may be missing here or out of date"
	}
	w.files = sessionFiles("", now.Add(-lookBack))
	for i, path := range a.settings.Projects {
		project := Project{Path: path, Name: filepath.Base(path)}
		if err := w.lookAt(a, &v, &project, reads[i], online, handoffs, loans, now); err != nil {
			project.Problem = explain(a.home, err)
			a.notes(err, now)
		}
		v.Projects = append(v.Projects, project)
	}
	for plan, r := range w.against {
		if r.Since.After(a.resting[plan].Since) && a.resting[plan].Why == "" {
			if mine, err := load(true); err == nil && mine.rest(plan, r.Why, r.Since) == nil {
				a.resting = mine.resting
			}
		}
	}
	for i, t := range v.Tasks {
		if n := slices.IndexFunc(v.Projects, func(p Project) bool { return p.Path == t.Project }); n >= 0 && a.settings.OwnFirst && slices.Contains([]string{"stopped", "next", "going"}, t.State) {
			v.Tasks[i].No = w.passedOver(a, v.Projects[n].key(), t.Agent, now)
		}
	}
	slices.SortFunc(v.Tasks, func(x, y MyTask) int { return y.At.Compare(x.At) })
	slices.SortFunc(v.Requests, func(x, y Request) int { return y.Sent.Compare(x.Sent) })
	return v, nil
}

var hiddenEmail = regexp.MustCompile(`^(?:[0-9]+\+)?([A-Za-z0-9-]+)@users\.noreply\.github\.com$`)

// gitLogin is my name on GitHub, from github.user in git's settings or from the email that GitHub gives to hide mine.
func gitLogin() string {
	if name, err := exec.Command("git", "config", "--global", "github.user").Output(); err == nil {
		return strings.ToLower(strings.TrimSpace(string(name)))
	}
	email, _ := exec.Command("git", "config", "--global", "user.email").Output()
	if m := hiddenEmail.FindStringSubmatch(strings.TrimSpace(string(email))); m != nil {
		return strings.ToLower(m[1])
	}
	return ""
}

// findKinds asks GitHub once for each owner whether it is an organization or a person.
func (w *watcher) findKinds(a *app) {
	if w.kinds == nil {
		w.kinds = map[string]string{}
	}
	var owners []string
	for _, path := range a.settings.Projects {
		if r, err := a.checkout(path); err == nil {
			p := r.project()
			if _, known := w.kinds[p.Owner]; !known && p.Host == onGitHub && !slices.Contains(owners, p.Owner) {
				owners = append(owners, p.Owner)
			}
		}
	}
	found := make([]string, len(owners))
	each(owners, func(i int, owner string) {
		var got struct{ Type string }
		if err := gitHub("GET", "users/"+url.PathEscape(owner), nil, &got); err == nil || errors.Is(err, errNotFound) {
			found[i] = cmp.Or(got.Type, "unknown")
		}
	})
	for i, owner := range owners {
		if found[i] != "" { // Without an answer, the next look asks again.
			w.kinds[owner] = found[i]
		}
	}
}

// measure asks the agents how much is used. What they say about whose plans they are is for learn, once nobody else reads a.
func (w *watcher) measure(a *app) (learn func(*app) error) {
	type answer struct {
		name string
		view AgentView
		plan Plan
		org  string
		err  error
	}
	list := installed()
	answers := make(chan answer, len(list))
	for _, g := range list {
		go func() {
			u, err := g.usage(a.home)
			view := g.view(u)
			if err != nil {
				view.Problem, view.Out = explain(a.home, err), g.signedOut(err)
				view.alone = view.Problem
			} else if lends(g.name) {
				if err := g.tried(); err != nil {
					view.alone = inWords(err)
				}
			}
			plan, org := g.whose(u)
			answers <- answer{g.name, view, plan, org, err}
		}()
	}
	had := w.usage
	w.usage = map[string]AgentView{}
	found, orgs, failed := map[string]Plan{}, map[string]string{}, map[string]error{}
	for range list {
		got := <-answers
		got.view.Usage = got.view.Usage.after(had[got.name].Usage, time.Now())
		w.usage[got.name] = got.view
		if w.answers != nil {
			w.answers(got.view)
		}
		found[got.name], orgs[got.name], failed[got.name] = got.plan, got.org, got.err
	}
	return func(a *app) error {
		all := a.learn(found, orgs)
		for name, err := range failed {
			all = errors.Join(all, a.restIf(name, err))
			if !w.usage[name].Out && !errors.Is(err, errNoWeek) { // Those are for the person to settle.
				a.notes(as(check.Usage, err), time.Now())
			}
		}
		return all
	}
}

// lender is the agent of mine that would run this person's task: the first in my order with lend room and
// usage left, by the last reading.
func (w *watcher) lender(a *app, p Person, project string, loans []Loan, now time.Time) (name string, left float64, why string) {
	why = "no agent in your order can run a teammate's task here"
	first, byHand, room := true, "", 0.0
	names := a.turns(project, true)
	if len(names) == 0 { // Then they say why.
		names = a.lenders()
	}
	for _, name := range names {
		seen, ok := w.usage[name]
		if !ok {
			continue
		}
		left, reason, _ := a.room(p, name, project, seen.Usage, loans, now)
		if reason == "" && p.Rule.Offer == "start" && (agent{name: name}).mayAlone() != nil { // Another one can start without me.
			if byHand == "" {
				byHand, room = name, left
			}
			continue
		}
		if reason == "" {
			return name, left, ""
		}
		if first {
			why, first = reason, false
		}
	}
	if byHand != "" {
		return byHand, room, ""
	}
	return "", 0, why
}

// dated is the stop of a session with its reset. Antigravity's sessions tell only that they were refused, which can also be
// for a minute, so there the usage says whether a limit is reached and until when.
func (w *watcher) dated(s Session, now time.Time) *Stop {
	if s.Stop == nil || !s.Stop.Resets.IsZero() {
		return s.Stop
	}
	u := w.usage[s.Agent].Usage
	switch {
	case u.Percent >= 100 && u.Resets.After(now):
		return &Stop{s.Stop.At, u.Resets, true}
	case u.Five >= 100 && u.FiveResets.After(now):
		return &Stop{s.Stop.At, u.FiveResets, false}
	}
	return nil
}

func (w *watcher) lookAt(a *app, v *View, project *Project, got reading, online lineLook, handoffs []Handoff, loans []Loan, now time.Time) error {
	r := got.r
	if r.top == "" {
		return got.err
	}
	where := r.project()
	project.Host, project.Owner, project.Repo, project.Kind = where.Host, where.Owner, where.Repo, w.kinds[where.Owner]
	stopped, agents := w.recent(r.top, now)
	project.Agents = agents
	problems, from := []error{got.err}, online.carriers(r, got.boxes) // One task or carrier that fails must not hide the others.
	if got.err == nil && !online.alone() {
		problems = append(problems, a.joins(r, got.boxes))
		asks, err := a.asks(r, got.boxes)
		v.Asks = append(v.Asks, asks...)
		problems = append(problems, err)
	}
	theirs, err1 := a.parcels(where.key(), from, false)
	mine, err2 := a.parcels(where.key(), from, true)
	unread := errors.Join(err1, err2)
	if problems = append(problems, unread); len(from) == 0 || unread != nil && len(from) == 1 {
		return errors.Join(problems...)
	}
	// Whether what is not there is gone.
	gitSure, lineSure := unread == nil && got.err == nil, unread == nil && online.sure()
	gone := func(h Handoff) bool { return h.Line && lineSure || !h.Line && gitSure }
	whole := gitSure && (lineSure || online.line == nil)
	problems = append(problems, w.lookAtTheirs(a, v, project.Path, r, theirs, whole, online, loans, now))
	passed, touched, err := a.lookAtMine(v, project.Path, r, mine, gone, handoffs, now)
	if problems = append(problems, err); got.err == nil {
		problems = append(problems, w.lookAtStops(a, v, project.Path, r, stopped, handoffs, passed, touched, now))
	}
	return errors.Join(problems...)
}

// lookAtTheirs shows what teammates sent me, and says no for me where my rules do. With whole, what is not there is over.
func (w *watcher) lookAtTheirs(a *app, v *View, project string, r repo, theirs []parcel, whole bool, online lineLook, loans []Loan, now time.Time) error {
	var problems []error
	key := r.project().key()
	if whole {
		problems = append(problems, a.forget(r.top, theirs))
	}
	for _, p := range theirs {
		// A run that claims its task just after this look read the remote makes the box look like an old one.
		if p.declined() || p.takenBack() || a.replayed(&p) && w.auto.id != p.ID {
			continue
		}
		if a.again(p.person) && p.claim == nil { // Nothing goes to them, not even a no.
			v.Requests = append(v.Requests, Request{ID: p.ID, Project: project, Person: p.person.Name, Title: clean(p.Title), Sent: p.Sent, State: "new",
				Note: inWords(a.stopped(p.person))})
			continue
		}
		agent, left, why := w.lender(a, p.person, key, loans, now)
		odd := check.Why("")
		if p.back == nil {
			odd = p.odd()
		}
		out := why != "" || w.usage[agent].Out
		if out && w.leaves(a, &p, online, now) {
			continue
		}
		if p.claim == nil && (why != "" || p.tooOld(now) || out && w.left[p.ID] != (time.Time{}) && now.Sub(w.left[p.ID]) >= leaveFor()) ||
			w.auto.id != p.ID && a.refused(&p) {
			problems = append(problems, a.answer(&p, true, ""))
			continue
		}
		if odd != "" && a.site.Machine && w.auto.id != p.ID && !p.asks() { // Nobody is here to look at it.
			problems = append(problems, a.answer(&p, true, odd))
			continue
		}
		q := Request{ID: p.ID, Project: project, Person: p.person.Name, Title: clean(p.Title),
			Agent: agent, Sent: p.Sent, State: "new", Left: left}
		if p.back != nil {
			q.State, q.Half = "sent", strings.HasPrefix(p.back.Note, notFinished)
		} else if w.auto.id == p.ID {
			q.State = "running"
		} else if p.asks() {
			q.State, q.Note = "asking", marked(p.question.Text)
		} else if p.claim != nil {
			q.State = "taken"
		}
		q.Elsewhere = a.elsewhere(&p)
		// A task that began here is handed in when no agent may go on with it.
		q.may = p.person.Rule.Offer == "start" && !q.Elsewhere && !a.again(p.person)
		alone := w.usage[agent].alone
		if alone == "" && a.busyThere(agent) {
			alone = "your cloud machine works with this account now"
		}
		q.auto = alone == "" && a.startsItself(&p)
		if odd != "" && (q.State == "new" || q.State == "taken") {
			q.Note, q.Odd = odd.String(), true
		} else if q.may && q.State == "new" {
			q.Note = alone
		}
		for _, l := range loans {
			if l.Task == p.ID {
				q.Used += l.Used
			}
		}
		v.Requests = append(v.Requests, q)
	}
	return errors.Join(problems...)
}

// leaveFor is how long a task that can start without me waits for another computer of mine. Then this one says no.
func leaveFor() time.Duration { return every("HERDCTRL_LEAVE_FOR", 10*time.Minute) }

// leaves says whether this computer leaves a task that it can't do itself to another one of mine that is there and can.
func (w *watcher) leaves(a *app, p *parcel, online lineLook, now time.Time) bool {
	loans, err := a.loans()
	if err != nil || p.claim != nil || !online.sure() || !online.otherCan(p.person, a.settings, loans, now) {
		return false
	}
	if p.person.Rule.Offer == "ask" { // The other one asks me now, and I can take longer than that.
		return true
	}
	if w.left == nil {
		w.left = map[string]time.Time{}
	}
	if w.left[p.ID].IsZero() {
		w.left[p.ID] = now
	}
	return now.Sub(w.left[p.ID]) < leaveFor()
}

// lookAtMine shows what I passed on, cleans up what is over, and asks the next person when one cannot. It returns when
// each session was last passed on and not taken back, and the same with those that were. Gone says whether a box that is not
// among mine is over. Otherwise only its carrier gave no answer.
func (a *app) lookAtMine(v *View, project string, r repo, mine []parcel, gone func(Handoff) bool, handoffs []Handoff, now time.Time) (passed, touched map[string]time.Time, err error) {
	var problems []error
	passed, touched = map[string]time.Time{}, map[string]time.Time{}
	for _, h := range handoffs {
		if h.Project != r.top {
			continue
		}
		i := slices.IndexFunc(mine, func(p parcel) bool { return p.ID == h.ID })
		if h.State == "sending" && i >= 0 {
			h.State = "asked"
		}
		if h.Sent.After(touched[h.Session]) {
			touched[h.Session] = h.Sent
		}
		if h.State == "withdrawn" { // Whatever is on the remote under its name came later, from someone else.
			continue
		}
		if h.State != "sending" && h.Sent.After(passed[h.Session]) {
			passed[h.Session] = h.Sent
		}
		if h.State == "resumed" {
			if now.Sub(h.Sent) < freshReset {
				t := h.row(project)
				t.State = "going"
				v.resumed = append(v.resumed, t)
			}
			continue
		}
		if h.By != "" {
			if h.State != "closed" && (now.Before(h.Resets) || h.By == h.Agent && now.Sub(h.Sent) < freshReset) {
				v.Tasks = append(v.Tasks, h.row(project))
			}
			continue
		}
		t := h.row(project)
		t.Ready, t.Note, t.Person = now.After(h.Resets), h.Note, "someone"
		for _, p := range a.people {
			if p.Key == h.To {
				t.Person = p.Name
			}
		}
		tip := ""
		if i >= 0 {
			tip = mine[i].tip
		}
		switch {
		case h.State == "sending":
			continue
		case h.State == "kept" && (tip == "" || tip == h.Tip): // The result stays on the remote until the person is done with it.
		case i < 0:
			if t.unknown = !gone(h); h.State == "asked" && !t.unknown { // The other person is no longer connected, or someone removed the box.
				t.State = "declined"
			}
		case h.State == "applied" || h.State == "closed":
			if !r.applied(mine[i]) && mine[i].back != nil { // A newer result arrived.
				t.State = "back"
			} else {
				problems = append(problems, mine[i].by.drop(h.ID, mine[i].tip))
			}
		case mine[i].back != nil:
			t.State = "back"
		case mine[i].declined():
			t.State = "declined"
		case mine[i].asks():
			t.State, t.At, t.Note, t.Seen = "asking", mine[i].question.Sent, marked(mine[i].question.Text), digest(mine[i].rawQuestion)
		case mine[i].claim != nil:
			t.State, t.At = "taken", mine[i].claim.Sent
		}
		if i >= 0 && slices.Contains([]string{"taken", "asking", "declined"}, t.State) {
			t.Saved, t.Progress = mine[i].saved != nil, mine[i].progress(now)
		}
		var no check.Why
		if i >= 0 && t.State == "declined" && mine[i].claim.Why.Refuses() {
			no = mine[i].claim.Why
			t.Note, t.Odd = no.Says(), true
		}
		if t.State == "back" {
			t.Note, t.At = mine[i].back.text(), mine[i].back.Sent
			if a.settings.WhenBack == "put" {
				problems = append(problems, a.putBack(r, mine[i], &t))
			}
		}
		if t.State == "closed" {
			continue
		}
		if t.State == "back" || t.State == "applied" {
			t.Saved = halfDone(t.Note)
		}
		t.tip = tip
		mineAgain := t.Ready && !t.Resets.IsZero() // My limit has reset, so nobody else needs to be asked.
		if a.settings.WhenOut == "send" && !mineAgain && !t.unknown && no == "" && (t.State == "declined" || t.State == "asked" && now.Sub(h.Sent) > answerWithin) {
			if next, ok := a.next(handoffs, h.Session, h.Agent, h.Sent.Add(-lookBack), r.project().key()); ok {
				problems = append(problems, a.passOn(project, h.Session, next, &t, func() error { _, err := a.withdraw(h.ID, tip); return err }))
			}
		}
		v.Tasks = append(v.Tasks, t)
	}
	return passed, touched, errors.Join(problems...)
}

// putBack brings a result in by itself, unless it changes what my agent or git is told. That waits for me to look. So does
// a save, because anyone who can push could make it the result, and whatever letsIn keeps out.
func (a *app) putBack(r repo, p parcel, t *MyTask) error {
	if p.takenBack() {
		return nil
	}
	files, err := r.touched(p.back.Patch)
	if err != nil || slices.ContainsFunc(files, steers) {
		return err
	}
	now, err := load(true) // A look can take a while, and the person may have changed their mind.
	if err != nil || now.settings.WhenBack != "put" || now.letsIn(p, false) != nil {
		return err
	}
	if _, err := a.bring(r, p); err != nil {
		return err
	}
	h, err := a.handoff(p.ID)
	t.State = h.State
	return err
}

// lookAtStops shows the sessions that a limit ended, and hands them to a teammate or another agent of mine when I
// said so. After its limit has reset, the newest one can go on itself.
func (w *watcher) lookAtStops(a *app, v *View, project string, r repo, stopped []Session, handoffs []Handoff, passed, touched map[string]time.Time, now time.Time) error {
	var problems []error
	for i, s := range stopped {
		mayGoOn := i == 0 && now.After(s.Stop.Resets) && a.settings.WhenReset == "continue" && about(s.Agent).resumes && !v.going(project, s)
		if _, no := a.barred(s.Agent, r.project().key(), false); no != "" {
			mayGoOn = false
		}
		if passed[s.ID].After(s.Stop.At) {
			// Nobody took it before my own limit reset, so it comes back first.
			waits := slices.IndexFunc(v.Tasks, func(t MyTask) bool {
				return t.Project == project && t.Session == s.ID && (t.State == "asked" || t.State == "declined") && !t.unknown
			})
			if !mayGoOn || waits < 0 {
				continue
			}
			t := v.Tasks[waits]
			v.Tasks = slices.Delete(v.Tasks, waits, waits+1)
			if v.away(project) {
				v.Tasks = append(v.Tasks, t)
				continue
			}
			if _, err := a.withdraw(t.ID, t.tip); err != nil {
				v.Tasks, problems = append(v.Tasks, t), append(problems, err)
				continue
			}
		}
		if now.After(s.Stop.Resets) {
			if mayGoOn && !v.away(project) {
				h, err := a.handOver(r.top, s, s.Agent)
				if err == nil {
					v.Tasks = append(v.Tasks, h.row(project))
				}
				problems = append(problems, err)
			}
			continue
		}
		t := MyTask{Project: project, Agent: s.Agent, Session: s.ID, Title: s.Title, State: "stopped", At: s.Stop.At, Resets: s.Stop.Resets}
		if a.settings.OwnFirst {
			t.Next = w.nextAgent(a, r.project().key(), s.Agent, now)
		}
		// Two agents must not work in one checkout at once, so only the newest stop goes on by itself.
		if t.Next != "" && now.Sub(s.Stop.At) < freshStop && !v.going(project, s) && !v.away(project) {
			h, err := a.handOver(r.top, s, t.Next)
			if err == nil {
				t.ID, t.State, t.At = h.ID, h.State, h.Sent
			}
			problems = append(problems, err)
		}
		// Every session of a checkout would carry the same changed files, so only the newest goes by itself.
		if t.Next == "" && !v.away(project) && a.settings.sends(*s.Stop, now) && now.Sub(s.Stop.At) < freshStop && !touched[s.ID].After(s.Stop.At) {
			if next, ok := a.next(handoffs, s.ID, s.Agent, s.Stop.At, r.project().key()); ok {
				problems = append(problems, a.passOn(project, s.ID, next, &t, nil))
			}
		}
		v.Tasks = append(v.Tasks, t)
	}
	return errors.Join(problems...)
}

// recent lists the sessions of a checkout that a usage limit ended and that wait for its reset or had it just now, and
// the agents that were used there recently.
func (w *watcher) recent(top string, now time.Time) (out []Session, agents []string) {
	used := map[string]bool{}
	for _, f := range w.files {
		if f.filedApart(top) {
			continue
		}
		key := top + "\x00" + f.path
		seen, ok := w.sessions[key]
		if !ok || !seen.changed.Equal(f.changed) {
			s, mine, err := f.read(top, false)
			seen = seenSession{f.changed, s, mine && err == nil}
			if w.sessions == nil {
				w.sessions = map[string]seenSession{}
			}
			seen.session = Session{} // Keep the cache small: a look shows only the title of a stopped session.
			if seen.mine && s.Stop != nil {
				seen.session = Session{Agent: s.Agent, ID: s.ID, Stop: s.Stop, Title: s.titled()}
			}
			seen.session.Against, seen.session.AgainstAt = s.Against, s.AgainstAt
			w.sessions[key] = seen
		}
		used[f.agent] = used[f.agent] || seen.mine
		if s := seen.session; seen.mine && ofAccount(s.Against) && now.Sub(s.AgainstAt) < freshStop && s.AgainstAt.After(w.against[f.agent].Since) {
			if w.against == nil {
				w.against = map[string]Resting{}
			}
			w.against[f.agent] = Resting{Why: s.Against, Since: s.AgainstAt}
		}
		s := seen.session
		if s.Stop = w.dated(s, now); seen.mine && s.Stop != nil && now.Sub(s.Stop.Resets) < freshReset {
			out = append(out, s)
		}
	}
	slices.SortFunc(out, func(x, y Session) int { return y.Stop.At.Compare(x.Stop.At) })
	for _, name := range planNames() {
		if used[name] {
			agents = append(agents, name)
		}
	}
	return out, agents
}

// going says whether an agent of mine went on in the project and may still work there. One that went on after its reset
// does not when s stopped later, because a limit stops every session of an agent.
func (v *View) going(project string, s Session) bool {
	return slices.ContainsFunc(slices.Concat(v.Tasks, v.resumed), func(t MyTask) bool {
		return t.Project == project && (t.State == "next" || t.State == "going") && !(t.Next == t.Agent && t.Agent == s.Agent && s.Stop.At.After(t.At))
	})
}

func (v *View) away(project string) bool {
	return slices.ContainsFunc(v.Tasks, func(t MyTask) bool {
		return t.Project == project && slices.Contains([]string{"asked", "taken", "asking"}, t.State)
	})
}

func (v *View) alert(now time.Time) {
	joined := map[string]bool{} // by code, because one person can join in several projects at once
	for _, inv := range v.Invites {
		if inv.State == "used" && now.Sub(inv.Used) < 24*time.Hour && !joined[inv.Code] {
			joined[inv.Code] = true
			body := "You can now finish each other's tasks."
			switch {
			case inv.Confirmed == "":
				body += " Their code is " + inv.Code + ". Check it with them."
			case inv.GitHub == "": // Anyone who had the link could answer.
				body += " They are " + inv.Confirmed + " on GitHub. If you did not invite them, remove them."
			}
			v.Alerts = append(v.Alerts, Alert{"joined-" + inv.Code, inv.Joined + " joined", body})
		}
	}
	if c := v.Cloud; c != nil && c.New {
		v.Alerts = append(v.Alerts, Alert{"machine-new", "Your cloud has a new machine", "It gets your key only after your yes, in Settings."})
	}
	if c := v.Cloud; c != nil && c.Ran != nil && c.Ran.Bad {
		if l := c.Ran.Lines; len(l) > 0 && l[0].Strange {
			v.Alerts = append(v.Alerts, Alert{fmt.Sprint("machine-", l[0].At.Unix()), "Something strange ran on your cloud machine", "It is not from herdctrl. Look at it in Settings."})
		} else {
			v.Alerts = append(v.Alerts, Alert{"machine-" + c.Ran.Last.Format(time.DateOnly), "Too much ran on your cloud machine to check it all", "Something else than herdctrl could be in it. Look at it in Settings."})
		}
	}
	told := map[string]bool{}
	for _, ask := range v.Asks {
		if !told[ask.By] {
			told[ask.By] = true
			v.Alerts = append(v.Alerts, Alert{"ask-" + ask.By, ask.Name + " wants to work with you", "They are " + ask.GitHub + " on GitHub. Accept, and you can finish each other's tasks."})
		}
	}
	if n := v.Newcomer; n != nil {
		v.Alerts = append(v.Alerts, Alert{"newcomer-" + n.ID, "A new " + cmp.Or(n.System, "computer") + " wants to join", "If it is yours, type the code that it shows. If not, say so."})
	}
	for _, g := range v.Agents {
		if g.Said != "" {
			v.Alerts = append(v.Alerts, Alert{fmt.Sprint("rests-", g.Agent, g.since.Unix()), "Your " + g.Title + " rests", g.Said + " " + g.Do})
		}
	}
	for _, q := range v.Requests {
		if q.State == "running" {
			v.Alerts = append(v.Alerts, Alert{"running-" + q.ID, title(q.Agent) + " works on a task from " + q.Person, q.Title})
		}
		if q.State == "new" && !q.auto {
			v.Alerts = append(v.Alerts, Alert{"new-" + q.ID, q.Person + " ran out and asks for your help", q.Title})
		}
	}
	for _, t := range v.Tasks {
		add := func(id, title string) { v.Alerts = append(v.Alerts, Alert{t.State + "-" + id, title, t.Title}) }
		switch {
		case t.State == "stopped" && t.Next != "":
			add(fmt.Sprint(t.Session, t.At.Unix()), fmt.Sprintf("%s reached its limit. Let %s go on?", title(t.Agent), title(t.Next)))
		case t.Next != "" && t.Next == t.Agent:
			v.Alerts = append(v.Alerts, Alert{"next-" + t.ID, title(t.Agent) + " goes on, because its limit has reset", t.Title})
		case t.State == "next" || t.State == "going":
			v.Alerts = append(v.Alerts, Alert{"next-" + t.ID, fmt.Sprintf("%s goes on where %s stopped", title(t.Next), title(t.Agent)), t.Title})
		case t.State == "stopped" && len(v.People) > 0 && !(v.Settings.WhenOut == "send" && v.away(t.Project)):
			// One limit can stop many sessions at once.
			id := fmt.Sprint(t.Agent, t.Resets.Unix())
			if !slices.ContainsFunc(v.Alerts, func(x Alert) bool { return x.ID == "stopped-"+id }) {
				add(id, "You reached your usage limit. Pass this on?")
			}
		case t.State == "taken" && t.Ready && !t.Resets.IsZero():
			v.Alerts = append(v.Alerts, Alert{"reset-" + t.ID, "Your limit has reset, and " + t.Person + " still has your task", t.Title})
		case t.State == "asked" && t.Ready && !t.Resets.IsZero():
			v.Alerts = append(v.Alerts, Alert{"reset-" + t.ID, "Your limit has reset, and " + t.Person + " has not taken your task yet", t.Title})
		case t.State == "asking":
			v.Alerts = append(v.Alerts, Alert{"asking-" + t.Seen, "The agent of " + t.Person + " asks you something", t.Note})
		case t.State == "kept" && v.Settings.WhenBack == "put":
			add(t.ID, "The result of "+t.Person+" waits on a branch for you")
		case t.State == "back" && t.Saved:
			add(t.ID+fmt.Sprint(t.At.Unix()), "What "+t.Person+" had done is ready for your files")
		case t.State == "back":
			add(t.ID+fmt.Sprint(t.At.Unix()), t.Person+" sent your task back")
		case t.State == "declined" && t.Odd:
			v.Alerts = append(v.Alerts, Alert{"declined-" + t.ID, "Nobody's agent does this one", t.Note})
		case t.State == "declined":
			add(t.ID, t.Person+" can't take this now")
		case t.State == "applied" && t.Ready && !t.Resets.IsZero():
			add(t.ID, "Your limit has reset. Ready to continue")
		}
	}
}

// each works on a few of the list at a time, so that a hundred projects do not start a hundred gits at once.
func each[T any](list []T, do func(int, T)) {
	var working sync.WaitGroup
	free := make(chan struct{}, 12)
	for i, x := range list {
		free <- struct{}{}
		working.Go(func() {
			defer func() { <-free }()
			do(i, x)
		})
	}
	working.Wait()
}
