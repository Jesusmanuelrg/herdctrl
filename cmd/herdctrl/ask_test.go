package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// gh stands in for GitHub's own tool. GH_ME is who is signed in, and the folder GH_HUB is GitHub: a file for each
// gist, and "pushers" with who can push.
func gh(args []string) {
	me, hub := os.Getenv("GH_ME"), os.Getenv("GH_HUB")
	if me == "" {
		os.Exit(4)
	}
	id := func(login string) int64 { return int64(len(login)*1000) + int64(strings.ToLower(login)[0]) }
	method, path := args[5], strings.Split(args[6], "?")[0]
	parts := strings.Split(path, "/")
	pushers, _ := os.ReadFile(filepath.Join(hub, "pushers"))
	logins := strings.Fields(string(pushers))
	missing := func() { fmt.Fprintln(os.Stderr, "gh: Not Found (HTTP 404)"); os.Exit(1) }
	var out any
	switch {
	case path == "graphql":
		text, _ := io.ReadAll(os.Stdin)
		if strings.Contains(string(text), "viewer") { // One organization wants another sign-in, so GitHub answers in part.
			fmt.Println(`{"data":{"viewer":{"following":{"nodes":[{"login":"friend","name":"Fría Lund"}]},"organizations":{"nodes":[null,{"login":"acme","membersWithRole":{"nodes":[{"login":"stranger","name":"José Strange"},{"login":"ana","name":"Ana"}]}}]}}},"errors":[{}]}`)
			os.Exit(1)
		}
		if strings.Contains(string(text), "org:") {
			os.Exit(1)
		}
		out = json.RawMessage(`{"data":{"search":{"nodes":[{},{"login":"josefar","name":"Jose Far"},{"login":"stranger","name":"José Strange"},{"login":"noname","name":null}]}}}`)
	case path == "user":
		out = Account{Login: me, ID: id(me)}
	case method == "DELETE":
		if os.Remove(filepath.Join(hub, parts[1]+".gist")) != nil {
			missing()
		}
		return
	case path == "users/acme":
		out = map[string]string{"login": "acme", "type": "Organization"}
	case parts[0] == "users" && len(parts) == 2:
		if !slices.Contains(append(logins, "stranger"), parts[1]) {
			missing()
		}
		out = map[string]any{"login": parts[1], "id": id(parts[1]), "type": "User"}
	case parts[0] == "users":
		list := []gist{}
		files, _ := filepath.Glob(filepath.Join(hub, "*.gist"))
		for _, file := range files {
			var g gist
			data, _ := os.ReadFile(file)
			if json.Unmarshal(data, &g) == nil && g.Owner.Login == parts[1] {
				list = append(list, g)
			}
		}
		out = list
	case strings.HasSuffix(path, "/collaborators"):
		list := []map[string]string{{"login": "robot", "type": "Bot"}}
		for _, login := range logins {
			list = append(list, map[string]string{"login": login, "type": "User"})
		}
		out = list
	case strings.HasSuffix(path, "/commits"):
		out = json.RawMessage(`[{"author":null,"commit":{"author":{"name":"Nobody"}}},{"author":{"login":"eve"},"commit":{"author":{"name":"Eve Stone"}}}]`)
	case strings.HasSuffix(path, "/permission"):
		right := "read"
		if slices.Contains(logins, parts[4]) {
			right = "write"
		}
		out = map[string]string{"permission": right}
	default:
		missing()
	}
	_ = json.NewEncoder(os.Stdout).Encode(out)
}

// hadGist leaves someone as an older herdctrl did when they signed in, with the name of their key on GitHub.
func (p *person) hadGist(hub string) {
	p.t.Helper()
	a := p.loaded()
	me := Account{Login: p.name, ID: int64(len(p.name)*1000) + int64(p.name[0])}
	g := gist{ID: random(), Description: keyPrefix + a.key, Owner: me, Created: time.Now()}
	data, _ := json.Marshal(g)
	me.Gist, me.Key = g.ID, a.key
	if err := errors.Join(os.WriteFile(filepath.Join(hub, g.ID+".gist"), data, 0o600), a.write("github.json", me)); err != nil {
		p.t.Fatal(err)
	}
}

// team gives ana, eve and bob, who can push to one project, have never met, and are signed in with GitHub.
func team(t *testing.T) (ana, eve, bob *running) {
	t.Helper()
	ps := people(t, "ana", "jan", "eve", "bob")
	hub := t.TempDir()
	if err := os.WriteFile(filepath.Join(hub, "pushers"), []byte("ana bob eve"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out []*running
	for _, p := range []*person{ps[0], ps[2], ps[3]} {
		p.env = append(p.env, "GH_ME="+p.name, "GH_HUB="+hub)
		p.herdctrl("me", p.name)
		p.hadGist(hub)
		r := p.app()
		r.do(order{Do: "add project", Path: p.checkout})
		if v := r.do(order{Do: "sign in"}); !v.SignedIn || v.Login != p.name {
			t.Fatalf("%s is not signed in: %+v", p.name, v.View)
		}
		out = append(out, r)
	}
	return out[0], out[1], out[2]
}

func (r *running) teams() []Team {
	r.p.t.Helper()
	var got []Team
	r.list(order{Do: "teams"}, &got)
	return got
}

func (r *running) stateOf(login string) string {
	r.p.t.Helper()
	for _, t := range r.teams() {
		for _, p := range t.People {
			if p.Login == login {
				return p.Projects[0].State
			}
		}
	}
	return "missing"
}

func TestInvitingByGitHubName(t *testing.T) {
	t.Parallel()
	ana, eve, bob := team(t)
	got := ana.teams()
	if len(got) != 1 || got[0].Owner != acme || len(got[0].People) != 2 || got[0].People[0].Name != "Eve Stone" || got[0].People[1].Login != "bob" {
		t.Fatalf("teams %+v", got)
	}
	ana.do(order{Do: "ask", Label: "@eve"})
	if s := ana.stateOf("eve"); s != "asked" {
		t.Errorf("eve is %q", s)
	}
	if v := bob.do(order{Do: "look"}); len(v.Asks) != 0 {
		t.Errorf("bob sees an invitation for eve: %+v", v.Asks)
	}
	v := eve.do(order{Do: "look"})
	if len(v.Asks) != 1 || v.Asks[0].GitHub != "ana" || len(v.Alerts) != 1 {
		t.Fatalf("eve sees %+v and %+v", v.Asks, v.Alerts)
	}
	if v = eve.do(order{Do: "join", Link: v.Asks[0].Link}); len(v.Asks) != 0 || v.person("ana") == nil || v.person("ana").GitHub.Login != "ana" {
		t.Errorf("after joining: %+v and %+v", v.Asks, v.People)
	}
	v = ana.do(order{Do: "look"})
	p := v.person("eve")
	if p == nil || len(p.Places) != 1 || p.Places[0] != v.Projects[0].key() || p.GitHub.Login != "eve" {
		t.Fatalf("ana works with %+v", p)
	}
	if v.Projects[0].Kind != "Organization" {
		t.Errorf("acme is %q", v.Projects[0].Kind)
	}
	if v.Invites[0].Confirmed != "eve" || strings.Contains(v.Alerts[0].Body, "code") {
		t.Errorf("ana still has to compare a code: %+v %+v", v.Invites, v.Alerts)
	}
	if s := ana.stateOf("eve"); s != "together" {
		t.Errorf("eve is %q", s)
	}
	ana.do(order{Do: "look"})
	if left := ana.p.branches("ask-"); len(left) != 0 {
		t.Errorf("left on the remote: %v", left)
	}
}

func TestFindingPeopleByAPartOfTheirName(t *testing.T) {
	t.Parallel()
	ana, _, _ := team(t)
	for text, want := range map[string]string{
		"jose":     "stranger/acme josefar/ noname/",
		"lund fri": "friend/following josefar/ stranger/ noname/",
		"stranger": "stranger/acme josefar/ noname/",
		"bob":      "bob/ josefar/ stranger/ noname/",
		"org:x":    "josefar/ stranger/ noname/",
		"j":        "",
	} {
		var got []Found
		ana.list(order{Do: "find people", Label: text}, &got)
		var found []string
		for _, f := range got {
			found = append(found, f.Login+"/"+f.Of)
			if f.Name == "" {
				t.Errorf("%s has no name", f.Login)
			}
		}
		if strings.Join(found, " ") != want {
			t.Errorf("%q finds %q, not %q", text, found, want)
		}
	}
	ana.do(order{Do: "sign out"})
	if _, problem := ana.ask(order{Do: "find people", Label: "jose"}); !strings.Contains(problem, "sign in") {
		t.Errorf("signed out: got %q", problem)
	}
}

func TestAskCanBeCancelledOrIgnored(t *testing.T) {
	t.Parallel()
	ana, eve, _ := team(t)
	v := ana.do(order{Do: "ask", Label: "eve", Place: acme})
	ana.do(order{Do: "cancel invite", ID: v.Invites[0].ID})
	ana.do(order{Do: "look"})
	if left := ana.p.branches("ask-"); len(left) != 0 {
		t.Errorf("cancelled, but still on the remote: %v", left)
	}
	ana.do(order{Do: "ask", Label: "eve", Place: acme})
	v = eve.do(order{Do: "look"})
	if len(v.Asks) != 1 {
		t.Fatalf("eve sees %+v", v.Asks)
	}
	eve.do(order{Do: "ignore ask", ID: v.Asks[0].ID})
	if v = eve.do(order{Do: "look"}); len(v.Asks) != 0 {
		t.Errorf("ignored, but shown: %+v", v.Asks)
	}
	for login, want := range map[string]string{"nobody": "nobody with the name", "../user": "nobody with the name", "stranger": "cannot push", "ana": "that is you", "eve": "already invited"} {
		got, problem := ana.ask(order{Do: "ask", Label: login})
		if !strings.Contains(problem, want) || (got.Kind == "no access") != (login == "stranger") {
			t.Errorf("%s: got %q %q", login, got.Kind, problem)
		}
	}
	ana.do(order{Do: "sign out"})
	if _, problem := ana.ask(order{Do: "ask", Label: "bob"}); !strings.Contains(problem, "sign in") {
		t.Errorf("signed out: got %q", problem)
	}
}

// Several checkouts of one remote find the same cancelled invitation. With many projects, a look also uses what a
// quiet remote answered before, and that list still named the deleted branch.
func TestCancellingAmongManyProjects(t *testing.T) {
	t.Parallel()
	ana, _, _ := team(t)
	ana.do(order{Do: "unshare", Person: "jan", Place: acme})
	for i := range manyProjects {
		dir := filepath.Join(ana.p.dir, fmt.Sprint("p", i))
		ana.p.git("init", "-q", dir)
		ana.p.git("-C", dir, "remote", "add", "origin", filepath.Join(ana.p.dir, "..", "remote.git"))
		ana.do(order{Do: "add project", Path: dir})
	}
	ana.do(order{Do: "ask", Label: "eve", Place: acme})
	ana.do(order{Do: "cancel invite", ID: ana.do(order{Do: "look"}).Invites[0].ID})
	for range 4 { // do fails the test when a project shows a problem
		ana.do(order{Do: "settings", Settings: &Settings{Name: "ana", WhenOut: "ask", WhenReset: "ask"}})
		time.Sleep(700 * time.Millisecond)
	}
	if left := ana.p.branches("ask-"); len(left) != 0 {
		t.Errorf("still on the remote: %v", left)
	}
}

// Whoever can push can write anything on an ask branch, and read what is there.
func TestForgedAsksAreNotShown(t *testing.T) {
	t.Parallel()
	ana, eve, bob := team(t)
	link := ana.do(order{Do: "invite", Place: acme, Label: "x"}).Link
	project := ana.do(order{Do: "look"}).Projects[0].key()
	bobs := bob.p.key()
	for why, change := range map[string]func(*invitation){
		"a whole owner":       func(l *invitation) { l.Place = acme },
		"another project":     func(l *invitation) { l.Project, l.Place = acme+"/other", acme+"/other" },
		"over":                func(l *invitation) { l.Expires = time.Now().Add(-time.Hour).Unix() },
		"no account":          func(l *invitation) { l.GitHub = "" },
		"bob, as ana":         func(l *invitation) { l.Key = bobs },
		"an account's gists?": func(l *invitation) { l.GitHub = "ana/gists?x=" },
		"a bad name":          func(l *invitation) { l.Name = "../x" },
		"nothing wrong":       func(*invitation) {},
	} {
		id := random()[:16]
		data, _ := json.Marshal(asking{forged(t, link, func(l *invitation) { l.Place, l.Project, l.ID = project, project, id; change(l) }), hashed("eve")})
		eve.p.write("ask", string(data))
		blob := strings.TrimSpace(eve.p.git("hash-object", "-w", "ask"))
		eve.p.git("update-index", "--add", "--cacheinfo", "100644,"+blob+",ask")
		tree := strings.TrimSpace(eve.p.git("write-tree"))
		commit := strings.TrimSpace(eve.p.git("commit-tree", "-m", "x", tree))
		eve.p.git("push", "-q", "origin", commit+":refs/herdctrl/ask-"+id)
		if v := eve.do(order{Do: "look"}); (len(v.Asks) == 1) != (why == "nothing wrong") {
			t.Errorf("%s: shown %+v", why, v.Asks)
		}
		eve.p.git("push", "-q", "origin", ":refs/herdctrl/ask-"+id)
	}
}

func TestOnlyTheInvitedAccountCanAnswer(t *testing.T) {
	t.Parallel()
	ana, eve, bob := team(t)
	ana.do(order{Do: "ask", Label: "eve"})
	link := eve.do(order{Do: "look"}).Asks[0].Link // Bob can read the same branch.
	bob.do(order{Do: "join", Link: link})
	v := ana.do(order{Do: "look"})
	if v.person("bob") != nil || v.Invites[0].State != "open" {
		t.Fatalf("bob answered for eve: %+v %+v", v.People, v.Invites)
	}
	eve.do(order{Do: "join", Link: link})
	if v = ana.do(order{Do: "look"}); v.person("eve") == nil {
		t.Errorf("eve could not join after that: %+v", v.People)
	}
}

func TestANewComputerIsTheSamePerson(t *testing.T) {
	ps := people(t, "ana", "jan", "one", "two", "three", "four")
	t.Setenv("HERDCTRL_HOME", filepath.Join(ps[0].dir, "herdctrl"))
	app, err := load(true)
	if err != nil {
		t.Fatal(err)
	}
	welcome := func(from int, who Account, want string) {
		t.Helper()
		if name, err := app.welcome("eve", ps[from].key(), acme, who, time.Now()); err != nil || name != want {
			t.Fatalf("became %q, want %q: %v", name, want, err)
		}
	}
	eve := Account{Login: "eve", ID: 7}
	welcome(2, eve, "eve")
	if err := app.write("loans/x.json", Loan{Person: ps[2].key(), Used: 4}); err != nil {
		t.Fatal(err)
	}
	welcome(3, eve, "eve")
	loans, _ := app.loans()
	if len(app.people) != 2 || app.people[1].Key != ps[3].key() || loans[0].Person != ps[3].key() {
		t.Errorf("%+v %+v", app.people, loans)
	}
	// I said on another computer that they have a new key, and GitHub does not know them.
	app.people[1].GitHub = Account{}
	next := app.people[1]
	next.Before, next.Key = append(next.Before, next.Key), ps[2].key()
	if err := app.takeNote(Note{People: []Person{app.people[0], next}, Peers: app.peers}.tidy()); err != nil {
		t.Fatal(err)
	}
	if loans, _ = app.loans(); loans[0].Person != next.Key {
		t.Errorf("what they used stayed with the old key: %+v", loans)
	}
	app.people[1].GitHub = eve
	welcome(4, Account{Login: "eva", ID: 8}, "eve-2")
	welcome(5, Account{}, "eve-3")
	if len(app.maybe(app.people[1])) != 1 || len(app.maybe(app.people[2])) != 1 || len(app.maybe(app.people[0])) != 0 {
		t.Errorf("%+v", app.people)
	}
	// Whoever says themselves which key is their next one can come back with another name.
	app.people[0].Held = ps[1].key()
	app.people[0].Key = ps[0].key()
	if name, err := app.welcome("jan-mac", ps[1].key(), acme, Account{}, time.Now()); err != nil || len(app.maybe(app.people[0])) != 1 {
		t.Errorf("%s %v %+v", name, err, app.people[0])
	}
}

// Keys are public, so anyone can publish another person's key under their own account and make a link with it.
func TestNobodyTakesOverAPersonIKnow(t *testing.T) {
	t.Parallel()
	ana, eve, bob := team(t)
	ana.do(order{Do: "ask", Label: "eve"})
	eve.do(order{Do: "join", Link: eve.do(order{Do: "look"}).Asks[0].Link})
	ana.do(order{Do: "look"})
	stolen, _ := json.Marshal(gist{ID: "g", Description: keyPrefix + eve.p.key(), Owner: Account{Login: "bob", ID: 99}})
	hub := strings.TrimPrefix(bob.p.env[len(bob.p.env)-1], "GH_HUB=")
	if err := os.WriteFile(filepath.Join(hub, "stolen.gist"), stolen, 0o600); err != nil {
		t.Fatal(err)
	}
	link := forged(t, bob.do(order{Do: "invite", Place: acme, Label: "ana"}).Link, func(l *invitation) { l.Key = eve.p.key() })
	if _, problem := ana.ask(order{Do: "join", Link: link}); !strings.Contains(problem, "its key is the one of eve") {
		t.Errorf("got %q", problem)
	}
	if p := ana.do(order{Do: "look"}).person("eve"); p == nil || p.GitHub.Login != "eve" || slices.Contains(p.Places, acme) {
		t.Errorf("eve is now %+v", p)
	}
}

// A computer that was sold or stolen still holds a key that GitHub confirms.
func TestALinkFromAnOldComputerDoesNotReplaceTheNewKey(t *testing.T) {
	t.Parallel()
	ana, eve, bob := team(t)
	is := eve.p.loaded().github
	old, _ := json.Marshal(gist{ID: "old", Description: keyPrefix + bob.p.key(), Owner: Account{Login: is.Login, ID: is.ID}, Created: time.Now().Add(-time.Hour)})
	hub := strings.TrimPrefix(bob.p.env[len(bob.p.env)-1], "GH_HUB=")
	if err := os.WriteFile(filepath.Join(hub, "old.gist"), old, 0o600); err != nil {
		t.Fatal(err)
	}

	// The old computer, which bob has, is not eve for someone who has yet to meet her either.
	link := forged(t, bob.do(order{Do: "invite", Place: acme, Label: "ana"}).Link, func(l *invitation) { l.Name, l.GitHub = "eve", "eve" })
	if _, problem := ana.ask(order{Do: "join", Link: link}); !strings.Contains(problem, "an old key of eve") {
		t.Errorf("got %q", problem)
	}
	asks := bob.p.loaded()
	asks.settings.Name, asks.github.Login = "eve", "eve"
	r, err := asks.checkout(bob.p.checkout)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := asks.offer(r, Invite{ID: random()[:16], Place: r.project().key(), Project: r.project().key(), Secret: make([]byte, 32), State: "open", Expires: time.Now().Add(time.Hour), GitHub: "ana"}); err != nil {
		t.Fatal(err)
	}
	if v := ana.do(order{Do: "look"}); len(v.Asks) != 0 {
		t.Errorf("the old computer asks as eve: %+v", v.Asks)
	}
	ana.do(order{Do: "ask", Label: "eve"})
	link = eve.do(order{Do: "look"}).Asks[0].Link
	bob.do(order{Do: "join", Link: link})
	if v := ana.do(order{Do: "look"}); len(v.People) != 1 || v.Invites[0].State != "open" {
		t.Fatalf("the old computer answered for eve: %+v %+v", v.People, v.Invites)
	}

	eve.do(order{Do: "join", Link: link})
	ana.do(order{Do: "look"})
	link = forged(t, bob.do(order{Do: "invite", Place: acme, Label: "ana"}).Link, func(l *invitation) { l.Name, l.GitHub = "eve", "eve" })
	if _, problem := ana.ask(order{Do: "join", Link: link}); !strings.Contains(problem, "an old key of eve") {
		t.Errorf("got %q", problem)
	}
	// The old computer can also answer an invitation, and say that it is eve's.
	mine := filepath.Join(bob.p.dir, "herdctrl", "github.json")
	if err := os.WriteFile(mine, []byte(`{"Login":"eve","ID":1,"Gist":"old","Key":"`+bob.p.key()+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	bob.do(order{Do: "join", Link: ana.do(order{Do: "invite", Place: acme, Label: "eve"}).Link})
	if p := ana.do(order{Do: "look"}).person("eve"); p.Key != eve.p.key() {
		t.Error("the old computer is eve now")
	}
}

func TestANewKeyFileMeansSignedOut(t *testing.T) {
	t.Parallel()
	_, eve, _ := team(t)
	if err := os.Remove(filepath.Join(eve.p.dir, "herdctrl", "key")); err != nil {
		t.Fatal(err)
	}
	if v := eve.do(order{Do: "look"}); v.SignedIn {
		t.Error("signed in with a key that GitHub does not have")
	}
	if v := eve.do(order{Do: "sign in"}); !v.SignedIn {
		t.Error("could not sign in again")
	}
}

func TestARemovedPersonIsNotLetBackIn(t *testing.T) {
	t.Parallel()
	ana, eve, _ := team(t)
	ana.do(order{Do: "ask", Label: "eve"})
	link := eve.do(order{Do: "look"}).Asks[0].Link
	other := ana.do(order{Do: "invite", Place: acme, Label: "eve"}).Link
	eve.do(order{Do: "join", Link: other})
	if v := ana.do(order{Do: "look"}); v.person("eve") == nil || !slices.ContainsFunc(v.Alerts, func(x Alert) bool { return strings.Contains(x.Body, "They are eve on GitHub") }) {
		t.Fatalf("%+v %+v", v.People, v.Alerts)
	}
	ana.do(order{Do: "remove", Person: "eve"})
	_, _ = eve.ask(order{Do: "join", Link: link}) // It fails when ana's herdctrl has already taken the invitation back.
	if v := ana.do(order{Do: "look"}); v.person("eve") != nil {
		t.Errorf("eve is back: %+v", v.Invites)
	}
}

// Without gh a person cannot sign in, but can still check whose key it is in an invitation they got.
func TestWithoutGhAKeyIsStillConfirmed(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Path == "/users/eve/gists" {
			fmt.Fprint(w, `[{"id":"g1","description":"herdctrl key abc","created_at":"2026-12-01T00:00:00Z","owner":{"login":"eve","id":7}}]`)
		}
	}))
	defer server.Close()
	real := gitHubAPI
	gitHubAPI = server.URL + "/"
	defer func() { gitHubAPI = real }()
	t.Setenv("PATH", "")
	if got, err := confirm("eve", "abc", true); err != nil || got.ID != 7 {
		t.Errorf("%+v %v", got, err)
	}
	if _, err := confirm("eve", "other", true); err == nil {
		t.Error("a key that eve did not publish is hers")
	}
}

// GitHub tells who may push only to someone who is signed in there. Whoever has no gh, or is signed out of it, hears that.
func TestWithoutGhTheAppSaysWhatToDo(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Path == "/users/eve" {
			fmt.Fprint(w, `{"login":"eve","id":7}`)
			return
		}
		http.Error(w, `{"message":"Requires authentication"}`, http.StatusUnauthorized)
	}))
	defer server.Close()
	real := gitHubAPI
	gitHubAPI = server.URL + "/"
	defer func() { gitHubAPI = real }()
	ana := people(t, "ana", "jan")[0]
	ana.hadGist(t.TempDir())
	t.Setenv("PATH", "/usr/bin:/bin") // as in people, but without its gh
	a := ana.loaded()
	a.settings.Projects = []string{ana.checkout}
	if got, err := a.teams(); err != nil || len(got) != 1 || !got[0].Unknown || !got[0].NoGh {
		t.Errorf("teams %+v %v", got, err)
	}
	if err := a.askTeammate("eve", ""); err == nil || !strings.Contains(err.Error(), "gh auth login") || !strings.Contains(err.Error(), "link") {
		t.Errorf("asking eve: %v", err)
	}
}
