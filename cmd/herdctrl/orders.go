package main

import (
	"slices"
	"time"
)

// order is one thing the person asked for in the app.
type order struct {
	Do                                       string
	ID, Project, Session, Person, Note, Path string
	Place                                    string   // an owner such as github.com/acme, or one project
	Label                                    string   // whom an invitation is for, as I call them
	Link                                     string   // an invitation, as it was pasted
	Include                                  []string // files that looked like secrets and were checked
	On                                       bool     // for own, follow and skill
	Paths                                    []string // for follow: the projects that the page shows under its switch
	Mine                                     bool     // for show: a result that came back to me
	Seen                                     string   // for take and back: which box the person looked at
	Rule                                     *Rule
	Settings                                 *Settings
}

func (o order) passing() passing {
	return passing{dir: o.Project, to: o.Person, session: o.Session, note: o.Note, include: o.Include}
}

// words are an answer that goes to the page with the view as it is after the order.
type words string

func saying(said string, err error) (any, error) { return words(said), err }

// orders are what the page can ask for. bare and loads hold up nothing, so they are for what waits for a remote or looks
// through many folders. edits is for people and settings, which need no remote and so never wait for a look. single waits for
// the look or the action that goes on, and looks itself afterwards.
var orders = map[string]func(*server, order) (any, error){
	"follow":      bare(func(s *server, o order) (any, error) { return words(""), s.follow(o.Place, o.On, o.Paths) }),
	"suggest":     loads(func(_ *server, a *app, _ order) (any, error) { return a.suggest(), nil }),
	"teams":       loads(func(_ *server, a *app, _ order) (any, error) { return a.teams() }),
	"find people": loads(func(_ *server, a *app, o order) (any, error) { return a.findPeople(o.Label) }),
	"invite": loads(func(s *server, a *app, o order) (any, error) {
		if o.Place == "" {
			return nil, errNoPlace
		}
		_, link, err := a.invite("", o.Place, o.Label, "")
		if err != nil {
			return nil, err
		}
		return s.changed("", link)
	}),
	"invite link": loads(func(s *server, a *app, o order) (any, error) {
		link, err := a.linkAgain(o.ID)
		if err != nil {
			return nil, err
		}
		return s.changed("", link)
	}),
	"add plan": loads(func(s *server, a *app, o order) (any, error) { return words(""), s.signInPlan(a, o.ID, true) }),
	"sign in plan": loads(func(s *server, a *app, o order) (any, error) {
		now := s.addingNow()
		return words(""), s.signInPlan(a, o.ID, now != nil && now.Agent == o.ID && now.fresh)
	}),
	"check plan": bare(func(s *server, _ order) (any, error) {
		now := s.addingNow()
		if now == nil {
			return nil, sorry("nothing is signing in now")
		} else if now.State == "done" {
			return words(""), nil
		}
		err := s.checkAdded(now)
		if err == nil {
			now.stop()
		}
		return words(""), err
	}),
	"stop adding": bare(func(s *server, _ order) (any, error) {
		s.showing.Lock()
		now := s.adding
		s.adding = nil
		s.showing.Unlock()
		if now != nil {
			now.stop()
		}
		return words(""), nil
	}),
	"whose plan": loads(func(_ *server, a *app, o order) (any, error) { return words(""), a.sayWhose(o.ID, o.Place, o.Label) }),
	"go on plan": loads(func(_ *server, a *app, o order) (any, error) { return words(""), a.letGoOn(o.ID) }),
	"remove plan": loads(func(_ *server, a *app, o order) (any, error) {
		return words("Removed, and signed out on this computer"), a.removePlan(o.ID)
	}),
	"update": bare(func(s *server, _ order) (any, error) { // It reads none of my files, because a new version may be what mends them.
		if err := s.renew(true); err != nil {
			return nil, err
		}
		s.wanted = true
		go s.leave()
		return map[string]string{}, nil
	}),
	"skill": bare(func(_ *server, o order) (any, error) { return saying(setSkill(o.On)) }),
	"link cloud": loads(func(s *server, a *app, o order) (any, error) {
		_, _, err := s.link(a, o.Note, a.github.Login == "") // If the line does not answer now, signing in asks it again.
		return words(""), err
	}),
	"unlink cloud": loads(func(_ *server, a *app, _ order) (any, error) {
		err := a.unlinkCloud()
		if err == nil && a.github.Login != "" && a.github.Gist == "" { // Only the line could say who I am.
			_, err = a.signOut()
		}
		return words("Unlinked. Your key is gone from herdctrl.com"), err
	}),
	"retry cloud": loads(func(_ *server, a *app, _ order) (any, error) { return words(""), a.retryCloud(false) }),
	"trust cloud": loads(func(_ *server, a *app, _ order) (any, error) { return words(""), a.retryCloud(true) }),
	"approve computer": loads(func(_ *server, a *app, o order) (any, error) {
		if typed(o.Note) == "" {
			return nil, errNotCode
		}
		return words("It has your people and rules now"), a.newcomer(o.ID, o.Note)
	}),
	"refuse computer": loads(func(_ *server, a *app, o order) (any, error) { return words("It did not join"), a.newcomer(o.ID, "") }),
	"name computer": loads(func(_ *server, a *app, o order) (any, error) {
		name := plainName(o.Label)
		if name == "" {
			return nil, sorry("give it a name")
		}
		return words(""), a.computer(o.ID, "name", map[string]string{"name": name})
	}),
	"remove computer": loads(func(_ *server, a *app, o order) (any, error) {
		return words("Removed"), a.computer(o.ID, "remove", struct{}{})
	}),
	"ask again": bare(func(s *server, _ order) (any, error) {
		s.wantCode()
		return words(""), nil
	}),
	"start anew":      loads(func(s *server, a *app, _ order) (any, error) { return words(""), s.startAnew(a) }),
	"connected again": loads(func(_ *server, a *app, _ order) (any, error) { return words(""), a.saidAgain() }),
	"sign in":         loads(func(s *server, a *app, _ order) (any, error) { return saying(s.signIn(a)) }),
	"sign out": loads(func(_ *server, a *app, _ order) (any, error) {
		gist := a.github.Gist
		if a.github.Login == "" {
			return words(""), nil
		}
		if err := a.unlinkCloud(); err != nil { // The line says who I am as long as this computer is linked.
			return nil, err
		}
		gone, err := a.signOut()
		if err == nil && !gone {
			return words("Signed out. Delete your old key yourself at gist.github.com/" + gist), nil
		}
		return words("Signed out"), err
	}),

	"ignore ask":    edits(func(a *app, o order) (any, error) { return words(""), a.ignoreAsk(o.ID) }),
	"cancel invite": edits(func(a *app, o order) (any, error) { return words(""), a.cancelInvite(o.ID) }),
	"remove":        edits(func(a *app, o order) (any, error) { return words(""), a.removePerson(o.Person) }),
	"same person":   edits(func(a *app, o order) (any, error) { return words(""), a.samePerson(o.Person, o.Label, o.On) }),
	"own":           edits(func(a *app, o order) (any, error) { return words(""), a.setOwn(o.Place, o.On) }),
	"rule": edits(func(a *app, o order) (any, error) {
		p, unknown := a.person(o.Person)
		if unknown != nil || o.Rule == nil || !o.Rule.valid() {
			return nil, sorry("a part of this rule is missing. Choose it again")
		}
		p.Rule = *o.Rule
		return words(""), a.savePeople()
	}),
	"share":   edits(func(a *app, o order) (any, error) { return a.shareAt(o, true) }),
	"unshare": edits(func(a *app, o order) (any, error) { return a.shareAt(o, false) }),
	"settings": edits(func(a *app, o order) (any, error) {
		if o.Settings == nil {
			return nil, sorry("the settings did not arrive. Open the page from herdctrl again")
		}
		changed := o.Settings.filled()
		if err := changed.check(); err != nil {
			return nil, err
		}
		changed.Met = slices.Clone(agentNames)
		changed.Projects, changed.Own, changed.Follow, changed.Skipped = a.settings.Projects, a.settings.Own, a.settings.Follow, a.settings.Skipped
		return words(""), a.write(settingsFile, changed)
	}),
	"add project":    edits(func(a *app, o order) (any, error) { return words(""), a.addProject(o.Path) }),
	"remove project": edits(func(a *app, o order) (any, error) { return words(""), a.removeProject(o.Path) }),

	"look": single(func(s *server, _ *app, _ order) (any, error) { return s.lookNow(true) }),
	"preview": single(func(_ *server, a *app, o order) (any, error) {
		out, err := a.prepare(o.passing())
		if err != nil {
			return nil, err
		}
		files, err := out.r.touched(out.Patch)
		return shownPatch{ID: out.ID, Odd: (&parcel{Task: out.Task}).odd().Says(), Message: out.Message, Patch: marked(string(out.Patch)), Files: files, Withheld: out.Withheld}.plain(), err
	}),
	"pass": single(func(_ *server, a *app, o order) (any, error) {
		out, err := a.prepare(o.passing())
		if err != nil {
			return nil, err
		}
		if o.ID != out.ID { // Only what the person saw may go.
			return nil, sorry("your files changed since you opened this. Look at it again")
		}
		return words("Sent to " + o.Person), a.send(out)
	}),
	"show":     single(func(_ *server, a *app, o order) (any, error) { return a.show(o) }),
	"withdraw": single(func(_ *server, a *app, o order) (any, error) { return saying(a.withdraw(o.ID, "")) }),
	"reply":    single(func(_ *server, a *app, o order) (any, error) { return saying(a.reply(o.ID, o.Note, o.Seen)) }),
	"decline": single(func(s *server, a *app, o order) (any, error) {
		if s.watcher.auto.id == o.ID {
			s.watcher.auto.stop()
		}
		_, p, err := a.find(o.Project, o.ID, false)
		switch {
		case err != nil:
			return nil, err
		case p.takenBack():
			return nil, sorry(p.person.Name + " already took this task back")
		case p.back != nil:
			return nil, sorry("your result is already on its way back")
		}
		return words(""), a.answer(p, true, "")
	}),
	"take": single(func(s *server, a *app, o order) (any, error) {
		r, p, err := a.find(o.Project, o.ID, false)
		if err != nil {
			return nil, err
		}
		// A copy that is here already was looked at when it was made.
		if work, bad := a.workOf(p.Task); bad == nil && exists(work) {
			o.Seen = digest(p.rawTask)
		}
		args := []string{"take", o.ID}
		if o.Seen != "" {
			args = append(args, "--accepted", o.Seen)
		}
		return words("Opened in your terminal"), s.terminal(r.top, args...)
	}),
	"back": single(func(_ *server, a *app, o order) (any, error) {
		r, p, err := a.find(o.Project, o.ID, true)
		if err != nil {
			return nil, err
		}
		done, box := p.done()
		switch {
		case done == nil:
			return nil, errNoResult
		case o.Seen == seen(box, a.doubt(*p)):
			return saying(a.takeBack(r, p))
		case a.doubt(*p) != "":
			return nil, sorry("there is something to know about this first. Look at it again")
		case p.back != nil:
			return nil, sorry("a newer result has arrived since you opened this. Look at it again")
		}
		return nil, sorry("more was saved since you opened this. Here it is, look at it again")
	}),
	"continue": single(func(s *server, a *app, o order) (any, error) {
		if _, err := a.handoff(o.ID); err != nil {
			return nil, err
		}
		return words("Opened in your terminal"), s.terminal(a.home, "continue", o.ID)
	}),
	"next":  single(func(s *server, a *app, o order) (any, error) { return saying(s.next(a, o.Project, o.Session)) }),
	"close": single(func(_ *server, a *app, o order) (any, error) { return words(""), a.finish(o.ID) }),
	"ask": single(func(_ *server, a *app, o order) (any, error) {
		return words("Invited " + o.Label), a.askTeammate(o.Label, o.Place)
	}),
	"preview join": single(func(_ *server, a *app, o order) (any, error) {
		j, _, err := a.preview(o.Link, "")
		return j, err
	}),
	"join": single(func(_ *server, a *app, o order) (any, error) { return saying(a.join(o.Link, "")) }),
}

func bare(do func(*server, order) (any, error)) func(*server, order) (any, error) {
	return func(s *server, o order) (any, error) {
		answer, err := do(s, o)
		if said, ok := answer.(words); ok && err == nil {
			return s.changed(string(said), "")
		}
		return answer, err
	}
}

func loads(do func(*server, *app, order) (any, error)) func(*server, order) (any, error) {
	return bare(func(s *server, o order) (any, error) {
		a, err := load(true)
		if err != nil {
			return nil, err
		}
		return do(s, a, o)
	})
}

func edits(do func(*app, order) (any, error)) func(*server, order) (any, error) {
	return loads(func(_ *server, a *app, o order) (any, error) {
		done, err := a.change()
		if err != nil {
			return nil, err
		}
		defer done()
		return do(a, o)
	})
}

func single(do func(*server, *app, order) (any, error)) func(*server, order) (any, error) {
	return func(s *server, o order) (any, error) {
		s.working.Lock()
		defer s.working.Unlock()
		a, err := load(true)
		if err != nil {
			return nil, err
		}
		answer, err := do(s, a, o)
		if said, ok := answer.(words); ok && err == nil {
			v, err := s.lookNow(false)
			return answered{v, string(said), ""}, err
		}
		return answer, err
	}
}

func (s *server) do(o order) (any, error) {
	run, ok := orders[o.Do]
	if !ok {
		return nil, sorry("this page and herdctrl do not fit together. Open the page from herdctrl again")
	}
	return run(s, o)
}

var (
	errNoPlace  = sorry("choose a place, such as github.com/acme")
	errNoResult = sorry("the result has not arrived yet")
)

func (s *server) addingNow() *Adding {
	s.showing.Lock()
	defer s.showing.Unlock()
	return s.adding
}

func (a *app) shareAt(o order, on bool) (any, error) {
	if o.Place == "" {
		return nil, errNoPlace
	}
	return saying(a.share(o.Person, o.Place, on))
}

// show is a task as someone sent it to me, or what came back of one of mine.
func (a *app) show(o order) (any, error) {
	r, p, err := a.find(o.Project, o.ID, o.Mine)
	if err != nil {
		return nil, err
	}
	shown, patch := shownPatch{Odd: p.odd().String(), Message: marked(p.Message), Withheld: p.Withheld, Seen: digest(p.rawTask)}, p.Patch
	if o.Mine {
		done, box := p.done()
		if done == nil {
			return nil, errNoResult
		}
		doubt := a.doubt(*p)
		shown, patch = shownPatch{Message: done.text(), Summary: marked(done.Summary), Note: marked(done.Note), Withheld: done.Withheld, Doubt: doubt, Seen: seen(box, doubt)}, done.Patch
	}
	if shown.Files, err = r.touched(patch); err != nil {
		return nil, err
	}
	shown.Patch, shown.Risky = marked(string(patch)), r.runsCode(patch, shown.Files)
	return shown.plain(), nil
}

// shownPatch is a task or a result as the app shows it. Files come from the patch and not from what someone wrote,
// each as "added<tab>removed<tab>path". Risky are those that can run programs by themselves.
type shownPatch struct {
	ID, Message, Summary, Note, Patch string
	Odd                               string // why nobody's agent should do it
	Doubt                             string // who may have made this result, so that it goes only on a branch
	Seen                              string // names the box this came from, and the doubt
	Files, Risky                      []string
	Withheld                          []Withheld
}

// plain marks what is invisible in the names of files, so that none looks like another.
func (s shownPatch) plain() shownPatch {
	for i, file := range s.Files {
		s.Files[i] = marked(file)
	}
	s.Withheld = slices.Clone(s.Withheld)
	for i, w := range s.Withheld {
		s.Withheld[i] = Withheld{marked(w.Path), marked(w.Reason)}
	}
	return s
}

type answered struct {
	View
	Said, Link string
}

// next lets my next agent go on with a session that stopped, when I said yes to it.
func (s *server) next(a *app, project, session string) (string, error) {
	r, err := a.checkout(project)
	if err != nil {
		return "", err
	}
	stopped, err := findSession(r.top, session)
	if err != nil {
		return "", err
	}
	if stopped.Stop = s.watcher.dated(stopped, time.Now()); stopped.Stop == nil {
		return "", sorry("this chat did not stop at a limit")
	}
	by := s.watcher.nextAgent(a, r.project().key(), stopped.Agent, time.Now())
	if by == "" {
		if no := s.watcher.passedOver(a, r.project().key(), stopped.Agent, time.Now()); no != nil {
			return "", sorryf("%s can't go on here. %s", a.shown(no.Agent), no.Why)
		}
		return "", sorry("none of your other plans has usage left")
	}
	stopped.Title = stopped.titled()
	h, err := a.handOver(r.top, stopped, by)
	if err != nil {
		return "", err
	}
	s.reopened[h.ID] = true
	if h.State != "next" {
		return "", sorryf("%s already went on with this task", title(h.By))
	}
	return title(h.By) + " goes on in your terminal", s.terminal(r.top, "continue", h.ID)
}

// changed answers a change with the view as it is now, and starts a look for the rest.
func (s *server) changed(said, link string) (any, error) {
	s.lookSoon()
	s.showing.Lock()
	defer s.showing.Unlock()
	err := s.view.refresh()
	return answered{s.shown(), said, link}, err
}
