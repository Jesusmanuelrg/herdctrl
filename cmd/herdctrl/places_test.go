package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// moves points a person's checkout at another project of the same bare remote, under another name.
func (p *person) moves(url string) {
	p.t.Helper()
	remote := filepath.Join(filepath.Dir(p.dir), "remote.git")
	p.git("remote", "set-url", "origin", url)
	p.git("config", "url."+remote+".insteadOf", url)
}

func TestTasksStayInsideTheirPlaces(t *testing.T) {
	t.Parallel()
	ps := people(t, "ana", "jan", "eve")
	ana, jan, eve := ps[0], ps[1], ps[2]
	ana.moves("git@github.com:ana/weekend.git")
	jan.moves("https://github.com/ana/weekend")

	out, err := ana.try("pass", "jan", "--yes")
	if err == nil {
		t.Errorf("a task left the places it may go to:\n%s", out)
	}
	says(t, out, "only in github.com/acme", "herdctrl share jan github.com/ana/weekend")
	if heads := ana.git("ls-remote", "origin"); strings.Contains(heads, "herdctrl/") {
		t.Errorf("something was pushed: %s", heads)
	}

	// Ana adds the project for Jan, but Jan has not, so Jan does not see the task.
	says(t, ana.herdctrl("share", "jan"), "You now work with jan in ana/weekend")
	id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
	says(t, jan.herdctrl("take", "--yes"), "Nothing to take")
	if out, err := jan.try("take", id, "--yes"); err == nil {
		t.Errorf("a task from outside ana's places was taken:\n%s", out)
	}
	j := jan.app()
	j.do(order{Do: "add project", Path: jan.checkout})
	if v := j.do(order{Do: "look"}); len(v.Requests) != 0 {
		t.Errorf("jan sees %+v", v.Requests)
	}
	j.do(order{Do: "share", Person: "ana", Place: "github.com/ana/weekend"})
	if v := j.do(order{Do: "look"}); len(v.Requests) != 1 || v.Projects[0].Host != "github.com" || v.Projects[0].Owner != "ana" || v.Projects[0].Repo != "weekend" {
		t.Errorf("jan sees %+v in %+v", v.Requests, v.Projects)
	}
	says(t, jan.herdctrl("take", id), "From ana")

	// Someone connected without a place, as everyone was before places, gets nothing.
	if err := os.WriteFile(filepath.Join(ana.dir, "herdctrl", "people.json"), []byte(`[{"Name":"eve","Key":"`+eve.key()+`"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := ana.try("pass", "eve", "--yes"); err == nil || !strings.Contains(out, "not chosen where") {
		t.Errorf("eve got a task without a place:\n%s", out)
	}
	if v := ana.app().do(order{Do: "look"}); len(v.People) != 1 || len(v.People[0].Places) != 0 {
		t.Errorf("eve shows as %+v", v.People)
	}
}

func TestAnOwnerCoversItsProjectsAddedLater(t *testing.T) {
	t.Parallel()
	ps := people(t, "ana", "jan")
	ana, jan := ps[0], ps[1]
	ana.moves("ssh://git@GitHub.com:22/Acme/Later.git")
	jan.moves("git@github.com:acme/later")
	a := ana.app()
	a.do(order{Do: "add project", Path: ana.checkout})
	v := a.do(order{Do: "look"})
	if p := v.Projects[0]; p.Host != "github.com" || p.Owner != "acme" || p.Repo != "later" || !slices.Equal(p.Agents, []string{"claude"}) || !slices.Equal(p.People, []string{"jan"}) {
		t.Errorf("project shown as %+v", p)
	}
	sent(t, ana.herdctrl("pass", "jan", "--yes"))
	jan.agentDoes(finishes)
	says(t, jan.herdctrl("take", "--yes"), "From ana", "Sent.")

	says(t, ana.herdctrl("unshare", "jan", "github.com/acme/app"), "still work with jan")
	says(t, ana.herdctrl("unshare", "jan", "github.com/acme"), "no longer work with jan")
	ana.write("app.txt", "another task\n")
	if out, err := ana.try("pass", "jan", "--yes"); err == nil {
		t.Errorf("sent after the place was removed:\n%s", out)
	}
	if v := a.do(order{Do: "look"}); len(v.Projects[0].People) != 0 {
		t.Errorf("still shown as shared: %+v", v.Projects[0])
	}
}

func TestLendIsPerAgent(t *testing.T) {
	t.Parallel()
	ps := people(t, "ana", "jan")
	ana, jan := ps[0], ps[1]
	j := jan.app()
	j.do(order{Do: "add project", Path: jan.checkout})
	lend := func(order_ []string, claude, codex float64) {
		j.do(order{Do: "settings", Settings: &Settings{Name: "jan", Order: order_, Lend: map[string]float64{"claude": claude, "codex": codex}, WhenOut: "ask", WhenReset: "ask"}})
	}
	id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
	jan.agentDoes("true")

	lend(nil, 4, 25)
	if q := j.do(order{Do: "look"}).Requests; len(q) != 1 || q[0].Agent != "claude" || q[0].Left != 4 {
		t.Errorf("request shown as %+v", q)
	}
	says(t, jan.herdctrl("take", id, "--yes"), "up to 4% of your Claude week")
	lend(nil, 0, 6)
	if q := j.do(order{Do: "look"}).Requests; len(q) != 1 || q[0].Agent != "codex" || q[0].Left != 6 {
		t.Errorf("request shown as %+v", q)
	}
	says(t, jan.herdctrl("take", id, "--yes"), "up to 6% of your Codex week")
	lend([]string{"codex", "claude"}, 30, 25)
	says(t, jan.herdctrl("take", id, "--yes"), "Codex week")
	lend(nil, 0, 0)
	out, err := jan.try("take", id, "--yes")
	if err == nil {
		t.Errorf("started with nothing to lend:\n%s", out)
	}
	says(t, out, "you lend none of your Claude week, and you lend none of your Codex week")
}

// TestNothingOpensTheLock has the rest. Here another agent of mine is next in my order, and then none.
func TestGravityNeverRunsATeammatesTask(t *testing.T) {
	t.Parallel()
	ps := people(t, "ana", "jan")
	ana, jan := ps[0], ps[1]
	jan.hasGravity()
	j := jan.app()
	j.do(order{Do: "add project", Path: jan.checkout})
	j.do(order{Do: "settings", Settings: &Settings{Name: "jan", Order: []string{"gravity", "codex"}, WhenOut: "ask", WhenReset: "ask"}})
	id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
	v := j.do(order{Do: "look"})
	if q := v.Requests; len(q) != 1 || q[0].Agent != "codex" {
		t.Errorf("request shown as %+v", q)
	}
	if !slices.ContainsFunc(v.Agents, func(g AgentView) bool { return g.Agent == "gravity" && g.Problem == "" && g.Percent < 100 }) {
		t.Errorf("Antigravity has no usage left to refuse with: %+v", v.Agents)
	}
	jan.agentDoes("true")
	says(t, jan.herdctrl("take", id, "--yes"), "Codex week")

	j.do(order{Do: "settings", Settings: &Settings{Name: "jan", Order: []string{"gravity"}, WhenOut: "ask", WhenReset: "ask"}})
	ana.write("app.txt", "a second task\n")
	id = sent(t, ana.herdctrl("pass", "jan", "--yes"))
	j.do(order{Do: "look"})
	if jan.gravityRan() {
		t.Error("Antigravity ran a teammate's task")
	}
	a := ana.app()
	a.do(order{Do: "add project", Path: ana.checkout})
	if !slices.ContainsFunc(a.do(order{Do: "look"}).Tasks, func(t MyTask) bool { return t.ID == id && t.State == "declined" }) {
		t.Error("a task that only Antigravity could run was not declined")
	}
}

func TestProjectNames(t *testing.T) {
	t.Parallel()
	for url, want := range map[string]string{
		"https://github.com/acme/web.git":            "github.com/acme/web",
		"https://user:token@GitHub.com/Acme/Web/":    "github.com/acme/web",
		"http://github.com:8080/acme/web":            "github.com/acme/web",
		"ssh://git@github.com:22/acme/web.git":       "github.com/acme/web",
		"git@github.com:acme/web.git":                "github.com/acme/web",
		"github.com:acme/web":                        "github.com/acme/web",
		"git://gitlab.example.com/group/sub/web.git": "gitlab.example.com/group/sub/web",
		"/srv/git/web.git":                           "",
		"file:///srv/git/web.git":                    "",
		"../web.git":                                 "",
		"c:/code/web":                                "",
		"https://github.com/acme":                    "",
		"https://github.com/acme/../web":             "",
	} {
		var p Project
		p.identify(url)
		if got := p.key(); got != want {
			t.Errorf("%s: %q, wanted %q", url, got, want)
		}
	}
	for _, bad := range []string{"github.com", "acme", "https://github.com/", "github.com/a b"} {
		if place, err := parsePlace(bad); err == nil {
			t.Errorf("%q became the place %q", bad, place)
		}
	}
}

func TestAProjectWithItsOwnPeople(t *testing.T) {
	t.Parallel()
	ps := people(t, "ana", "jan")
	ana, jan := ps[0], ps[1]
	const shop, web = "github.com/acme/shop", "github.com/acme/web"
	ana.moves("https://" + shop)
	jan.moves("https://" + shop)
	a := ana.app()
	a.do(order{Do: "add project", Path: ana.checkout})
	works := func(want bool, why string) {
		t.Helper()
		v := a.do(order{Do: "look"})
		if got := slices.Contains(v.Projects[0].People, "jan"); got != want {
			t.Errorf("%s: jan works here is %v", why, got)
		}
		if out, err := ana.try("pass", "jan", "--yes"); want != (err == nil) {
			t.Errorf("%s: pass says %v\n%s", why, err, out)
		}
	}
	works(true, "by the owner")
	a.do(order{Do: "own", Place: shop, On: true})
	works(true, "the same people at first")
	a.do(order{Do: "unshare", Person: "jan", Place: shop})
	works(false, "taken out of this project only")
	if out, err := ana.try("share", "jan", web); err != nil {
		t.Errorf("another project of the owner: %s", out)
	}
	works(false, "another project says nothing about this one")

	settings := a.do(order{Do: "look"}).Settings
	settings.Groups = []Group{{Name: "Studio", People: []string{"jan"}, Places: []string{"github.com/acme"}}}
	a.do(order{Do: "settings", Settings: &settings})
	works(false, "a group of the owner")
	settings.Groups[0].Places = []string{shop}
	a.do(order{Do: "settings", Settings: &settings})
	works(true, "a group of this project")
	v := a.do(order{Do: "remove", Person: "jan"})
	if len(v.Settings.Groups[0].People) != 0 {
		t.Error("someone who was removed is still in a group")
	}
}

func TestFollowingAnOwner(t *testing.T) {
	t.Parallel()
	ana := people(t, "ana", "jan")[0]
	ana.session("s2", map[string]any{"cwd": ana.checkout}, human("Fix the page"), agentSays("Done"))
	a := ana.app()
	has := func(want bool, o order) {
		t.Helper()
		if v := a.do(o); slices.ContainsFunc(v.Projects, func(p Project) bool { return p.Path == ana.checkout }) != want {
			t.Errorf("%+v left %+v, followed %v", o, v.Projects, v.Settings.Follow)
		}
	}
	has(false, order{Do: "follow", Place: "github.com/other", On: true})
	has(true, order{Do: "follow", Place: "github.com/acme", On: true})
	has(false, order{Do: "remove project", Path: ana.checkout})
	has(false, order{Do: "follow", Place: "github.com/other", On: true}) // The one I removed stays out.
	has(true, order{Do: "follow", Place: "*", On: true})
	has(false, order{Do: "follow", Place: "github.com/acme"})

	// Following nobody any more leaves a project that no owner has.
	mine := filepath.Join(ana.dir, "mine")
	ana.git("clone", "-q", filepath.Join(filepath.Dir(ana.dir), "remote.git"), mine)
	a.do(order{Do: "add project", Path: mine})
	has(true, order{Do: "follow", Place: "*", On: true})
	has(false, order{Do: "follow", Place: "*"})
	if v := a.do(order{Do: "look"}); len(v.Projects) != 1 || v.Projects[0].Path != mine {
		t.Errorf("left with %+v", v.Projects)
	}
}

func TestWhichClaudeModelATeammateGets(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		never       []string
		began, want string
		fails       bool
	}{
		{nil, "opus", "opus", false}, {nil, "fable", "opus", false}, {[]string{}, "fable", "fable", false}, {[]string{}, "", "", false},
		{[]string{"opus"}, "opus", "sonnet", false}, {[]string{}, "--dangerous", "", false}, {claudeModels, "opus", "", true},
	} {
		got, err := Settings{Never: c.never}.filled().claudeModel(c.began)
		if got != c.want || (err != nil) != c.fails {
			t.Errorf("never %v, began with %q: got %q, %v", c.never, c.began, got, err)
		}
	}
}

func TestAnOwnerTakesInItsProjects(t *testing.T) {
	t.Parallel()
	a := &app{home: t.TempDir()}
	if err := errors.Join(a.write("people.json", []Person{{Name: "jan", Places: []string{"github.com/acme/shop", "github.com/acme/web", "github.com/other/x"}}}),
		a.write("settings.json", Settings{Own: []string{"github.com/acme/web"}})); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		on     bool
		places []string // of shop, web, other/x and later, those where jan works with me
	}{
		{true, []string{"github.com/acme/shop", "github.com/acme/web", "github.com/other/x", "github.com/acme/later"}},
		{false, []string{"github.com/acme/web", "github.com/other/x"}},
	} {
		if _, err := a.share("jan", "github.com/acme", c.on); err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"github.com/acme/shop", "github.com/acme/web", "github.com/other/x", "github.com/acme/later"} {
			if a.worksWith(a.people[0], key) != slices.Contains(c.places, key) {
				t.Errorf("acme %v: wrong for %s", c.on, key)
			}
		}
	}
}
