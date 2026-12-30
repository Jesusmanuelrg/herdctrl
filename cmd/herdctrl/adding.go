package main

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"herdctrl/internal/check"
)

const signInWait = 15 * time.Minute

// Adding is a plan that I am signing in to now, with the agent's own sign-in in my browser.
type Adding struct {
	Agent   string // the plan's name
	State   string // "waiting", "done" or "failed"
	Problem string
	fresh   bool // it is a new one, and not one that signs in again
	stop    context.CancelFunc
}

// nextPlan is the name for one more plan of an agent. The agent's own place comes first, when nobody is signed in there.
func (s *server) nextPlan(a *app, name string) (string, error) {
	if !signsIn(name) || !first(name) {
		return "", sorry("herdctrl can add plans of Claude and Codex")
	}
	s.showing.Lock()
	defer s.showing.Unlock()
	for _, g := range s.view.Agents {
		if g.Agent == name && g.Problem != "" && a.plans[name].Tier == "" {
			return name, nil
		}
	}
	for n := '2'; n <= '9'; n++ {
		if _, ok := a.plans[name+string(n)]; !ok {
			return name + string(n), nil
		}
	}
	return "", sorry("nine plans of one agent is the most")
}

// signInPlan starts the agent's sign-in, which opens the browser by itself. With a name of an agent alone and fresh, it is
// for one more plan.
func (s *server) signInPlan(a *app, name string, fresh bool) error {
	var err error
	if fresh {
		if name, err = s.nextPlan(a, name); err != nil {
			return err
		}
	} else if !signsIn(name) || !slices.Contains(planNames(), name) {
		return sorryf("sign in to %s in its own window", cmp.Or(title(name), "this agent"))
	}
	g, err := program(name)
	if err != nil {
		return sorryf("%s is not installed here. Install it first, then add it again", title(agentOf(name)))
	}
	if !first(name) {
		if err := os.MkdirAll(planFolder(name), 0o700); err != nil {
			return err
		}
	}
	ctx, stop := context.WithTimeout(context.Background(), signInWait)
	cmd := g.command(ctx, about(name).signIn...)
	cmd.Dir = s.home
	ownGroup(cmd)
	cmd.Cancel = func() error { end(cmd, true); return nil }
	now := &Adding{Agent: name, State: "waiting", fresh: fresh, stop: stop}
	s.showing.Lock()
	had := s.adding
	s.adding = now
	s.showing.Unlock()
	if had != nil {
		had.stop()
	}
	if err := cmd.Start(); err != nil {
		stop()
		s.added(now, as(check.SignIn, sorryf("%s did not start its sign-in. Try again", title(name))))
		return nil
	}
	go func() {
		defer stop()
		if err := cmd.Wait(); err != nil { // What the agent writes can hold a code, so it goes nowhere.
			s.added(now, as(check.SignIn, sorry("the sign-in did not finish. Nothing changed. Open it again")))
			return
		}
		if err := s.checkAdded(now); err != nil {
			s.added(now, err)
		}
	}()
	return nil
}

// added says how a sign-in ended, unless another one began.
func (s *server) added(which *Adding, problem error) {
	s.showing.Lock()
	defer s.showing.Unlock()
	if s.adding != which || which.State == "done" {
		return
	}
	now := *which
	if now.State = "done"; problem != nil {
		now.State, now.Problem = "failed", explain(s.home, problem)
		s.notes(problem)
	}
	s.adding = &now
}

// checkAdded looks whether I am signed in now, and takes the plan into my list.
func (s *server) checkAdded(now *Adding) error {
	name := now.Agent
	g, err := program(name)
	if err != nil {
		return err
	}
	u, err := g.usage(s.home)
	found, org := g.whose(u)
	if err != nil && found.Tier == "" {
		return sorry("you're not signed in yet. Finish it in your browser first")
	}
	a, err := load(true)
	if err != nil {
		return err
	}
	for other, p := range a.plans {
		if now.fresh && other != name && agentOf(other) == agentOf(name) && p.Login != "" && p.Login == found.Login {
			return sorryf("that is your %s, which is here already. Sign in with the other account", a.shown(other))
		}
	}
	if now.fresh && !first(name) {
		if err := a.setPlans(func(plans map[string]Plan) error {
			plans[name] = Plan{Tier: found.Tier, Login: found.Login}
			return nil
		}); err != nil {
			return err
		}
	}
	if err := a.learn(map[string]Plan{name: found}, map[string]string{name: org}); err != nil {
		return err
	}
	if err := a.arrange(name); err != nil {
		return err
	}
	s.added(now, nil)
	go func() { _, _ = s.look(true) }()
	return nil
}

// arrange puts a new plan after the last one of its agent.
func (a *app) arrange(name string) error {
	done, err := a.change()
	if err != nil {
		return err
	}
	defer done()
	if slices.Contains(a.settings.Order, name) {
		return nil
	}
	at := len(a.settings.Order)
	for i, other := range a.settings.Order {
		if agentOf(other) == agentOf(name) {
			at = i + 1
		}
	}
	a.settings.Order = slices.Insert(a.settings.Order, at, name)
	a.settings = a.settings.filled()
	return a.saveSettings()
}

// removePlan signs out of a plan that herdctrl keeps, and forgets it. Its sessions stay on this computer.
func (a *app) removePlan(name string) error {
	if first(name) || !slices.Contains(planNames(), name) {
		return sorry("herdctrl removes only the plans that you added here. Sign out of this one in " + cmp.Or(title(name), "its agent"))
	}
	if g, err := program(name); err == nil {
		if err := g.signOut(); err != nil {
			return sorryf("%s did not sign out, so it is still here. Try again", a.shown(name))
		}
	}
	if c, err := a.cloud(); err == nil && c.Session != "" && !c.Machine { // Or the next one with this name would count as this one.
		if err := c.call("POST", "/api/agents/"+name+"/remove", map[string]string{}, new(any)); err != nil && !errors.As(err, new(refusal)) {
			return sorryf("herdctrl.com did not hear of it, so %s is still in your list. Try again when you're online", a.shown(name))
		}
	}
	if err := a.setPlans(func(plans map[string]Plan) error { delete(plans, name); return nil }); err != nil {
		return err
	}
	done, err := a.change()
	if err != nil {
		return err
	}
	defer done()
	a.settings.Order = slices.DeleteFunc(a.settings.Order, func(other string) bool { return other == name })
	delete(a.settings.Lend, name)
	delete(a.resting, name)
	return errors.Join(a.saveSettings(), a.write(restsFile, a.resting))
}

func (g agent) signOut() error {
	ctx, stop := context.WithTimeout(context.Background(), 30*time.Second)
	defer stop()
	return g.command(ctx, about(g.name).signOut...).Run()
}

// SigningIn is my own sign-in at herdctrl's site, which goes on in the browser.
type SigningIn struct {
	URL, Problem string
	state        string
	until        time.Time
}

// signIn says who I am. Whoever is linked is known already. Otherwise the site asks GitHub in the browser, and sends the
// browser back here with a code. Nothing is put on GitHub.
func (s *server) signIn(a *app) (said string, err error) {
	if a.site.Asks { // The page shows the code for the other computer.
		return "", nil
	}
	if known, err := a.knownByLine(); err != nil {
		return "", err
	} else if known {
		return "Signed in with GitHub", nil
	}
	if cloudAt() == "" { // Then GitHub's own gh says who I am, and only this computer hears it.
		me, err := ghUser()
		if errors.Is(err, errNoGh) {
			err = sorry("herdctrl signs in through GitHub's gh. Install it from cli.github.com, run gh auth login, and press this again")
		}
		if err != nil {
			return "", err
		}
		return "Signed in with GitHub", a.setGitHub(Account{Login: me.Login, ID: me.ID})
	}
	_, port, _ := strings.Cut(s.host, ":")
	now := &SigningIn{state: random(), until: time.Now().Add(signInWait)}
	now.URL = cloudAt() + "/connect?port=" + port + "&state=" + now.state
	s.showing.Lock()
	s.signing = now
	s.showing.Unlock()
	if os.Getenv("HERDCTRL_BROWSER") != "none" {
		if err := openURL(now.URL); err != nil {
			return "Your browser did not open. Open the link yourself", nil
		}
	}
	return "", nil
}

// knownByLine signs in with what the line knows of this computer, when it is linked.
func (a *app) knownByLine() (bool, error) {
	l, err := a.line()
	if l == nil {
		return false, err
	}
	has, err := a.whoIsWho(true)
	if errors.Is(err, errUnlinked) || err == nil && has.Me.ID == 0 {
		return false, nil
	} else if err != nil {
		return false, sorry("herdctrl.com can't be reached, so it can't say who you are. Try again in a few minutes")
	}
	return true, a.setGitHub(has.Me)
}

// setGitHub keeps a gist that a teammate with an older herdctrl may still read.
func (a *app) setGitHub(me Account) error {
	done, err := a.change()
	if err != nil {
		return err
	}
	defer done()
	gist := ""
	if a.github.ID == me.ID {
		gist = a.github.Gist
	}
	now := Account{Login: me.Login, ID: me.ID, Gist: gist, Key: a.key}
	if now == a.github {
		return nil
	}
	a.github = now
	return a.write(gitHubFile, a.github)
}

// signed is where the browser comes back to. Any page can open this address, so only the state that this program made counts,
// and only once.
func (s *server) signed(w http.ResponseWriter, q *http.Request) {
	s.showing.Lock()
	now := s.signing
	ok := now != nil && now.state != "" && q.FormValue("state") == now.state && time.Now().Before(now.until)
	if ok {
		s.signing = &SigningIn{URL: now.URL, until: now.until}
	}
	s.showing.Unlock()
	if !ok {
		smallPage(w, http.StatusBadRequest, "This sign-in is over", "It ran out, or it was used already. Go back to herdctrl. If you are not signed in there, press Continue with GitHub again.")
		return
	}
	asks := false
	a, err := load(true)
	if err == nil && q.FormValue("code") == "" {
		err = sorry("it was cancelled, or GitHub did not allow it. Nothing changed")
	}
	if err == nil {
		var unshown error
		asks, unshown, err = s.link(a, q.FormValue("code"), true)
		err = cmp.Or(err, unshown)
	}
	why := explain(s.home, err)
	s.showing.Lock()
	if s.signing = nil; err != nil {
		s.signing = &SigningIn{Problem: "The sign-in did not finish. " + capital(why)}
	}
	s.showing.Unlock()
	s.again()
	s.lookSoon()
	if err == nil && asks {
		smallPage(w, http.StatusOK, "Go back to herdctrl", "It shows a code to type on your other computer.")
		return
	}
	if err != nil {
		smallPage(w, http.StatusOK, "The sign-in did not finish", capital(ended(why))+" Go back to herdctrl and press Continue with GitHub again.")
		return
	}
	smallPage(w, http.StatusOK, "You're signed in", "You can close this page and go back to herdctrl.")
}

// link turns a code of the site into a link, and with show it shows the line my key, because the code said who I am. Unshown
// says why that did not work, which the link outlasts. Where I have other computers, this one now asks them.
func (s *server) link(a *app, code string, show bool) (asks bool, unshown, err error) {
	if err := a.linkCloud(code); err != nil {
		return false, nil, err
	}
	if show {
		unshown = a.showKey()
	}
	c, bad := a.cloud()
	if asks = bad == nil && c.Asks; asks {
		s.wantCode()
	}
	return asks, unshown, nil
}
