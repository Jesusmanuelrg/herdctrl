package main

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestWhatAPlanIs(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ agent, id, name, kind string }{
		{"claude", "pro", "Pro", personal}, {"claude", "max", "Max", personal}, {"claude", "team", "Team", work}, {"claude", "enterprise", "Enterprise", work},
		{"codex", "plus", "Plus", personal}, {"codex", "team", "Business", work}, {"codex", "self_serve_business_usage_based", "Business", work}, {"codex", "edu", "Edu", work},
		{"codex", "unknown", "", ""}, {"claude", "", "", ""}, {"claude", "something_new", "Business", work},
	} {
		if name, kind := tier(c.agent, c.id); name != c.name || kind != c.kind {
			t.Errorf("%s %s is %q %q", c.agent, c.id, name, kind)
		}
	}
	for name, same := range map[string]bool{"Fernly": true, "Fernly, Inc.": true, "FERNLY GmbH": true, "Fernly Labs": false, "ana@fernly.com's Organization": false, "": false} {
		if sameOrg(name, "fernly") != same {
			t.Errorf("%q and fernly: %v", name, !same)
		}
	}
}

func TestWhatISaidAboutAPlanStays(t *testing.T) {
	t.Parallel()
	owners := []string{"fernly", "ana"}
	team := Plan{Tier: "Team", Kind: work, Login: "one"}
	named := Plan{}.met(team, "Fernly", owners)
	if named.Org != "fernly" || !named.Held {
		t.Errorf("%+v", named)
	}
	if p := (Plan{}).met(team, "Something Else", owners); p.Kind != work || p.Org != "" || p.Held {
		t.Errorf("%+v", p)
	}
	said := Plan{Tier: "Team", Kind: personal, Said: true, Login: "one", Label: "Mine"}
	if p := said.met(team, "Something Else", owners); p.Kind != personal || p.Label != "Mine" {
		t.Errorf("what I said is gone: %+v", p)
	}
	if p := said.met(Plan{Tier: "Team", Kind: work, Login: "two"}, "Something Else", owners); p.Kind != work || p.Said {
		t.Errorf("another login keeps what I said about the one before: %+v", p)
	}
	if p := said.met(Plan{}, "", owners); p != said {
		t.Errorf("no answer changed it: %+v", p)
	}
}

// The order in which my plans take their turns, and the words for why one may not. TestEveryPlanInEveryProject says which may.
func TestWhichPlanMayWorkWhere(t *testing.T) {
	t.Parallel()
	const theirs, mine, other = "github.com/fernly/web", "github.com/ana/blog", "github.com/oak/shop"
	a := &app{home: t.TempDir(), settings: Settings{Order: []string{"claude", "claude2", "claude3", "codex", "gravity"}}.filled(), plans: map[string]Plan{
		"claude": {Tier: "Max", Kind: personal}, "claude2": {Tier: "Team", Kind: work, Org: "fernly"}, "claude3": {Tier: "Team", Kind: work}, "codex": {Tier: "Plus", Kind: personal}}}
	a.site.Companies = []Firm{{Org: "Fernly", Personal: true, Outside: 10, OutsideLeft: 4}}
	for project, want := range map[string][]string{mine: {"claude", "codex", "gravity", "claude2"}, theirs: {"claude2", "claude", "codex", "gravity"}} {
		if got := a.turns(project, false); !slices.Equal(got, want) {
			t.Errorf("in %s: %q, not %q", project, got, want)
		}
	}
	a.site.Companies = []Firm{{Org: "fernly", Outside: 50, OutsideLeft: 50}, {Org: "oak"}}

	// Each no names who says it.
	for name, want := range map[string]Use{"claude": {By: "oak", Why: "Oak doesn't allow personal plans on its projects"}, "claude2": {By: "fernly", Why: "Fernly keeps it for its own projects"}, "claude3": {Why: unsaid}} {
		if by, why := a.barred(name, other, false); by != want.By || why != want.Why {
			t.Errorf("%s: %q %q", name, by, why)
		}
	}
	if uses := a.uses(mine, []string{"claude", "codex"}); uses[1].Why != "Yours" {
		t.Errorf("%+v", uses)
	}
	a.settings.OwnFirst = true
	uses := a.uses(mine, []string{"claude", "claude2", "codex"})
	if len(uses) != 3 || uses[0].Why != "Yours" || uses[1].Why != "Yours, when Claude Max runs out" || uses[2].No {
		t.Errorf("%+v", uses)
	}
}

// The rules of docs/GUIDE.md once more, written without a look at the code, and asked for every plan in every project under
// every rule that a company can have. The proofs of the cloud count on this table.
func TestEveryPlanInEveryProject(t *testing.T) {
	t.Parallel()
	yesNo, cases, works := []bool{false, true}, 0, 0
	for _, told := range yesNo { // The site told about Fernly. If not, the strictest rules hold.
		for n := range 1 << 4 {
			on := func(i int) bool { return n>>i&1 == 1 }
			fernly := Firm{Org: "Fernly", Personal: on(0)}
			if on(1) {
				fernly.Outside = 10
			}
			if on(2) {
				fernly.OutsideLeft = 4
			}
			if on(3) {
				fernly.Agents = []string{"codex"}
			}
			if !told && n > 0 {
				break
			}
			for _, oak := range [][]Firm{nil, {{Org: "oak"}}, {{Org: "oak", Personal: true}}} {
				for _, p := range []Plan{{}, {Kind: personal}, {Kind: work}, {Kind: work, Org: "fernly"}, {Kind: work, Org: "oak"}} {
					for _, name := range []string{"claude2", "codex", "gravity"} {
						if name == "gravity" && p != (Plan{}) {
							continue
						}
						a := &app{home: t.TempDir(), settings: Settings{Order: []string{name}}.filled(), plans: map[string]Plan{name: p}, site: Cloud{Companies: oak}}
						if told {
							a.site.Companies = append(slices.Clone(oak), fernly)
						}
						for project, owner := range map[string]string{"github.com/fernly/web": "fernly", "github.com/oak/shop": "oak", "github.com/ana/blog": "", "/home/ana/notes": ""} {
							for _, lend := range yesNo {
								// A company is known here when the site told about it, or when it pays for a plan here.
								known := owner == "fernly" && told || owner == "oak" && oak != nil || owner != "" && p.Org == owner
								open := owner == "fernly" && told && fernly.Personal || owner == "oak" && oak != nil && oak[0].Personal
								payer := Firm{} // what the company behind the plan allows
								if p.Org == "fernly" && told {
									payer = fernly
								}
								want := false
								switch {
								case p.Kind == personal || name == "gravity":
									want = !known || open
								case p.Kind == work && p.Org != "" && (payer.Agents == nil || name == "codex"):
									want = owner == p.Org || !known && !lend && payer.Outside > 0 && payer.OutsideLeft > 0
								}
								by, why := a.barred(name, project, lend)
								if (why == "") != want || want && by != "" {
									t.Fatalf("%s %+v in %s, for others %v. Told %v %+v, oak %+v: %q %q, and it may be %v", name, p, project, lend, told, fernly, oak, by, why, want)
								}
								if turns := a.turns(project, lend); (len(turns) == 1) != (want && (!lend || lends(name))) {
									t.Fatalf("%s %+v in %s, for others %v: %q", name, p, project, lend, turns)
								}
								if cases++; want {
									works++
								}
							}
						}
					}
				}
			}
		}
	}
	t.Log(cases, "cases, and it may work in", works)
	if works == 0 || works == cases {
		t.Fatal("that is no table")
	}
}

func TestACompanysCodeStaysAtTheCompany(t *testing.T) {
	t.Parallel()
	a := &app{home: t.TempDir(), plans: map[string]Plan{}, site: Cloud{Companies: []Firm{{Org: "fernly", People: []string{"Jan"}}}}}
	jan, eve, link := Person{Name: "Jan", GitHub: Account{Login: "jan"}}, Person{Name: "Eve", GitHub: Account{Login: "eve"}}, Person{Name: "Zoe"}
	for p, may := range map[*Person]bool{&jan: true, &eve: false, &link: false} {
		if why := a.friendBarred(*p, "github.com/fernly/web"); (why == "") != may {
			t.Errorf("%s: %q", p.Name, why)
		}
		if why := a.friendBarred(*p, "github.com/ana/blog"); why != "" {
			t.Errorf("%s in my own: %q", p.Name, why)
		}
	}
	a.site.Companies[0].Personal = true
	if why := a.friendBarred(eve, "github.com/fernly/web"); why != "" {
		t.Error(why)
	}
}

func (r *running) plan(name string) AgentView {
	r.p.t.Helper()
	for _, g := range r.do(order{Do: "look"}).Agents {
		if g.Agent == name {
			return g
		}
	}
	return AgentView{}
}

// ana adds the Claude that her company pays for. It gets a folder of its own, helps in the company's project only, and
// never becomes hers.
func TestASecondPlanOfOneAgent(t *testing.T) {
	t.Parallel()
	ana := people(t, "ana", "jan")[0]
	ana.env = append(ana.env, "SIGNS_IN=team", "SIGNS_IN_AT=Acme, Inc.")
	r := ana.app()
	r.do(order{Do: "add project", Path: ana.checkout})
	r.do(order{Do: "add plan", ID: "claude"})
	eventually(t, "signed in", func() bool {
		v := r.view()
		return v.Adding != nil && v.Adding.State == "done" && v.Adding.Agent == "claude2"
	})
	r.do(order{Do: "stop adding"})
	p := r.plan("claude2")
	if p.Kind != work || p.Org != "acme" || !p.Held || !p.Lends || p.Shown != "Claude Team" {
		t.Fatalf("%+v", p)
	}
	v := r.do(order{Do: "look"})
	if !slices.Equal(v.Settings.Order, []string{"claude", "claude2", "codex", "gravity", "muse"}) || v.Settings.Lend["claude2"] != 30 {
		t.Errorf("%+v", v.Settings)
	}
	if uses := v.Projects[0].Uses; v.Projects[0].Company != "acme" || uses[0].Agent != "claude2" || uses[0].No || !uses[1].No || uses[1].By != "acme" {
		t.Errorf("%+v", v.Projects[0])
	}
	if _, problem := r.ask(order{Do: "whose plan", ID: "claude2"}); !strings.Contains(problem, "Acme pays for this") {
		t.Errorf("got %q", problem)
	}
	if _, problem := r.ask(order{Do: "whose plan", ID: "claude", Label: "ana@example.com"}); !strings.Contains(problem, "no email") {
		t.Errorf("got %q", problem)
	}
	if _, problem := r.ask(order{Do: "add plan", ID: "muse"}); !strings.Contains(problem, "plans of Claude and Codex") {
		t.Errorf("got %q", problem)
	}
	// The same login again is no new plan.
	r.do(order{Do: "add plan", ID: "claude"})
	eventually(t, "refused", func() bool {
		v := r.view()
		return v.Adding != nil && v.Adding.State == "failed" && strings.Contains(v.Adding.Problem, "is here already")
	})
	r.do(order{Do: "stop adding"})
	r.do(order{Do: "remove plan", ID: "claude2"})
	if v := r.do(order{Do: "look"}); slices.Contains(v.Settings.Order, "claude2") || r.plan("claude2").Agent != "" || exists(filepath.Join(ana.dir, "herdctrl", "plans", "claude2", "plan")) {
		t.Errorf("still here: %+v", v.Settings.Order)
	}
}

// A session of my own Claude stops in a company's project. Its own plan goes on, in its own folder.
func TestTheCompanysPlanGoesOnInItsProject(t *testing.T) {
	t.Parallel()
	ana := people(t, "ana", "jan")[0]
	home := filepath.Join(ana.dir, "herdctrl", "plans", "claude2")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"plan": "team", "org": "Acme"} {
		if err := os.WriteFile(filepath.Join(home, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	a := ana.loaded()
	if err := a.write("plans.json", map[string]Plan{"claude2": {}}); err != nil {
		t.Fatal(err)
	}
	if err := a.arrange("claude2"); err != nil {
		t.Fatal(err)
	}
	ana.agentDoes(`echo "$CLAUDE_CONFIG_DIR" > "$AGENT_LOG.folder"`)
	ana.runsOut(time.Now().Add(time.Hour))
	r := ana.app()
	r.ownFirst()
	r.do(order{Do: "add project", Path: ana.checkout})
	eventually(t, "the company's plan at work", func() bool {
		r.do(order{Do: "look"})
		got, _ := os.ReadFile(filepath.Join(ana.dir, "log.folder"))
		return strings.TrimSpace(string(got)) == home
	})
	if tasks := r.do(order{Do: "look"}).Tasks; len(tasks) != 1 || tasks[0].Next != "claude2" || tasks[0].No == nil || tasks[0].No.Agent != "codex" || tasks[0].No.By != "acme" {
		t.Errorf("%+v", tasks)
	}
}

func (r *running) ownFirst() {
	s := r.do(order{Do: "look"}).Settings
	s.OwnFirst = true
	r.do(order{Do: "settings", Settings: &s})
}

// Nothing goes on by itself with a plan that nobody named yet, and the app says so.
func TestAnUnknownPlanWaits(t *testing.T) {
	t.Parallel()
	ana := people(t, "ana", "jan")[0]
	if err := os.MkdirAll(filepath.Join(ana.dir, "codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ana.dir, "codex", "plan"), []byte("team"), 0o600); err != nil {
		t.Fatal(err)
	}
	ana.runsOut(time.Now().Add(time.Hour))
	r := ana.app()
	r.ownFirst()
	r.do(order{Do: "add project", Path: ana.checkout})
	if task := r.task("stopped"); task.Next != "" || task.No == nil || task.No.Agent != "codex" || task.No.Why != unsaid {
		t.Fatalf("%+v", task)
	}
	r.do(order{Do: "whose plan", ID: "codex"})
	if p := r.plan("codex"); p.Kind != personal {
		t.Fatalf("%+v", p)
	}
	if v := r.do(order{Do: "look"}); len(v.Tasks) != 1 || v.Tasks[0].Next != "codex" {
		t.Errorf("%+v", v.Tasks)
	}
}

// Signing in needs no gh and puts nothing on GitHub. The code counts only with the state that this app made, and once.
func TestSigningInThroughTheBrowser(t *testing.T) {
	t.Parallel()
	ana, w := people(t, "ana", "jan")[0], newWire(t)
	ana.env = append(ana.env, "HERDCTRL_CLOUD="+w.URL)
	w.set(func() { w.firms, w.staff = []Firm{{Org: "acme"}}, []string{"ana"} })
	r := ana.app()
	v := r.do(order{Do: "sign in"})
	if v.SignedIn || v.SigningIn == nil || !strings.HasPrefix(v.SigningIn.URL, w.URL+"/connect?port=") {
		t.Fatalf("%+v", v.SigningIn)
	}
	_, state, _ := strings.Cut(v.SigningIn.URL, "&state=")
	back := func(code, state string) int {
		res, err := http.Get(r.url + "/signed?code=" + code + "&state=" + state)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if got := back("ANAS-CODE", strings.Repeat("0", 32)); got != 400 {
		t.Errorf("an answer that nobody asked for got %d", got)
	}
	if got := back("ANAS-CODE", state); got != 200 {
		t.Errorf("got %d", got)
	}
	if got := back("ANAS-CODE", state); got != 400 {
		t.Errorf("the same answer again got %d", got)
	}
	eventually(t, "signed in", func() bool {
		v := r.do(order{Do: "look"})
		return v.SignedIn && v.Login == "ana" && len(v.Firms) == 1 && v.Firms[0].Org == "acme"
	})
	w.set(func() {
		if len(w.told) == 0 || w.told[0].Kind != personal {
			t.Errorf("the site heard %+v", w.told)
		}
	})
	if v := r.do(order{Do: "sign out"}); v.SignedIn || v.Cloud == nil || v.Cloud.Linked {
		t.Errorf("%+v", v.Cloud)
	}
}

// Someone who signed in with an older herdctrl showed their key in a gist, and the site never heard of this computer.
func TestSigningInAgainAfterAnOlderVersion(t *testing.T) {
	t.Parallel()
	ana, w := people(t, "ana", "jan")[0], newWire(t)
	ana.env = append(ana.env, "HERDCTRL_CLOUD="+w.URL)
	a := ana.loaded()
	if err := a.write("github.json", Account{Login: "ana", ID: 1, Gist: "old", Key: a.key}); err != nil {
		t.Fatal(err)
	}
	r := ana.app()
	if v := r.do(order{Do: "look"}); v.SignedIn || !v.Again || v.Cloud.Linked {
		t.Fatalf("signed in %v, again %v, linked %v", v.SignedIn, v.Again, v.Cloud.Linked)
	}
	if v := r.do(order{Do: "sign in"}); v.SigningIn == nil || !strings.HasPrefix(v.SigningIn.URL, w.URL+"/connect?port=") {
		t.Fatalf("%+v", v.SigningIn)
	}
	if v := r.do(order{Do: "link cloud", Note: "ANAS-CODE"}); !v.SignedIn || v.Again || !v.Cloud.Linked {
		t.Errorf("signed in %v, again %v, linked %v", v.SignedIn, v.Again, v.Cloud.Linked)
	}
}

// Someone who used the site for testing installs the herdctrl of the real one. It asks them to sign in there, and neither site hears
// the session of the other.
func TestMovingToAnotherSite(t *testing.T) {
	t.Parallel()
	ana, w := people(t, "ana", "jan")[0], newWire(t)
	var asked atomic.Int32
	old := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked.Add(1) }))
	defer old.Close()
	ana.env = append(ana.env, "HERDCTRL_CLOUD="+w.URL)
	a := ana.loaded()
	if err := errors.Join(a.write("github.json", Account{Login: "ana", ID: 1, Key: a.key}), a.write("cloud.json", Cloud{URL: old.URL, Session: "of the old site", Computer: "c1", Ready: true})); err != nil {
		t.Fatal(err)
	}
	r := ana.app()
	if v := r.do(order{Do: "look"}); v.SignedIn || !v.Again || v.Cloud.Linked {
		t.Fatalf("signed in %v, again %v, linked %v", v.SignedIn, v.Again, v.Cloud.Linked)
	}
	if v := r.do(order{Do: "link cloud", Note: "ANAS-CODE"}); !v.SignedIn || v.Again || !v.Cloud.Linked {
		t.Errorf("signed in %v, again %v, linked %v", v.SignedIn, v.Again, v.Cloud.Linked)
	}
	if n := asked.Load(); n != 0 {
		t.Errorf("the old site was asked %d times", n)
	}
	if c, err := ana.loaded().cloud(); err != nil || c.URL != w.URL {
		t.Error(c.URL, err)
	}
}

// The code is for those whose sign-in in the browser does not work, so it signs in like the browser does.
func TestSigningInWithACode(t *testing.T) {
	t.Parallel()
	ana, w := people(t, "ana", "jan")[0], newWire(t)
	ana.env = append(ana.env, "HERDCTRL_CLOUD="+w.URL)
	r := ana.app()
	if v := r.do(order{Do: "link cloud", Note: "ANAS-CODE"}); !v.Cloud.Linked || !v.SignedIn || v.Login != "ana" {
		t.Errorf("linked %v, signed in %v as %q", v.Cloud.Linked, v.SignedIn, v.Login)
	}
}

// The site can know a company's plan under the name that one of mine has here, from my cloud machine. A plan that only a
// person buys stays mine. One that a company buys becomes that company's.
func TestAPlanWithTheSameNameElsewhere(t *testing.T) {
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Path != "/api/me" {
			_, _ = io.WriteString(w, `{}`)
			return
		}
		_, _ = io.WriteString(w, `{"Agents": [{"Agent": "claude", "Kind": "work", "Org": "acme"}, {"Agent": "claude2", "Kind": "work", "Org": "acme"}]}`)
	}))
	defer site.Close()
	home := t.TempDir()
	t.Setenv("HERDCTRL_HOME", home)
	a := &app{home: home, plans: map[string]Plan{"claude": {Tier: "Max", Kind: personal}, "claude2": {Tier: "Team", Kind: personal, Said: true}}}
	if err := errors.Join(a.write("plans.json", a.plans), a.write("cloud.json", Cloud{URL: site.URL, Session: "s"})); err != nil {
		t.Fatal(err)
	}
	if err := a.syncPlans(time.Now(), true); err != nil {
		t.Fatal(err)
	}
	if p := a.plans["claude"]; p.Kind != personal || p.Org != "" || p.Held {
		t.Errorf("my own plan became %+v", p)
	}
	if p := a.plans["claude2"]; p.Kind != work || p.Org != "acme" || !p.Held {
		t.Errorf("the company's plan became %+v", p)
	}
}
