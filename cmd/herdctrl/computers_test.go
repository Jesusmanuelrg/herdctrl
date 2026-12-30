package main

import (
	"bytes"
	"crypto/hpke"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"herdctrl/internal/pact"
)

// withComputers gives the people of a test on a line that knows several computers of one person. The names after the first two are
// computers with nobody yet.
func withComputers(t *testing.T, names ...string) (ps []*person, w *wire) {
	t.Helper()
	ps, w = people(t, names...), newWire(t)
	w.several = true
	w.notes = map[string]*wireNote{}
	for _, p := range ps {
		p.env = append(p.env, "HERDCTRL_CLOUD="+w.URL)
	}
	for i, p := range ps[:2] {
		w.set(func() {
			w.computers[p.name] = &computer{login: p.name, id: fmt.Sprint("a", i), name: "Mac"}
			w.shows(p.loaded().key, p.name)
		})
		w.joins(p)
		if err := p.loaded().setGitHub(w.accounts[p.loaded().key]); err != nil {
			t.Fatal(err)
		}
	}
	return ps, w
}

// wasAsked is how often the line was asked something with this text in it.
func (w *wire) wasAsked(text string) (n int) {
	w.Lock()
	defer w.Unlock()
	for _, call := range w.calls {
		if strings.Contains(call, text) {
			n++
		}
	}
	return n
}

// shows waits until the page shows it.
func (r *running) shows(what string, ok func(v View) bool) (v View) {
	r.p.t.Helper()
	eventually(r.p.t, what, func() bool { v = r.view(); return ok(v) })
	return v
}

// carries says whether the line takes tasks from this person and for them. Their app may still say that it has no project.
func (w *wire) carries(p *person) (ok bool) {
	key, running := p.loaded().key, exists(filepath.Join(p.dir, "herdctrl", "address"))
	w.set(func() {
		ok = slices.Contains(w.links[key], "acme/app") && (!running || slices.ContainsFunc(slices.Collect(maps.Values(w.computers)), func(c *computer) bool {
			return c.key == key && slices.Contains(c.repos, "acme/app")
		}))
	})
	return ok
}

// joinsAs links a new computer and approves it on the old one.
func (r *running) joinsAs(old *running) {
	r.p.t.Helper()
	r.do(order{Do: "link cloud", Note: "CODE-" + old.p.name})
	code := r.shows("a code", func(v View) bool { return v.Joining != nil && v.Joining.Code != "" }).Joining.Code
	n := old.shows("the newcomer", func(v View) bool { return v.Newcomer != nil }).Newcomer
	old.do(order{Do: "approve computer", ID: n.ID, Note: code})
	r.shows("the other's people", func(v View) bool { return v.Joining == nil && v.SignedIn && len(v.People) > 0 })
}

func TestASecondComputerIsTheSamePerson(t *testing.T) {
	t.Parallel()
	ps, w := withComputers(t, "ana", "jan", "new")
	ana, fresh := ps[0], ps[2]
	a := ana.app()
	a.do(order{Do: "settings", Settings: &Settings{Name: "ana", WhenOut: "ask", WhenReset: "ask", Groups: []Group{{Name: "Studio", People: []string{"jan"}}}}})
	b := fresh.app()
	b.do(order{Do: "add project", Path: fresh.checkout})
	had := fresh.loaded().key

	b.do(order{Do: "link cloud", Note: "CODE-ana"})
	v := b.shows("a code", func(v View) bool { return v.Joining != nil && v.Joining.Code != "" })
	code := v.Joining.Code
	if len(code) != 14 || code[4] != '-' || code[9] != '-' || typed(code) == "" || len(v.People) != 0 {
		t.Errorf("%q %+v", code, v.People)
	}
	n := a.shows("the newcomer", func(v View) bool { return v.Newcomer != nil })
	if n.Newcomer.System != "Mac" || len(n.Newcomer.Public) != 0 || !slices.ContainsFunc(n.Alerts, func(x Alert) bool { return x.Title == "A new Mac wants to join" }) && a.do(order{Do: "look"}).Newcomer == nil {
		t.Errorf("%+v %+v", n.Newcomer, n.Alerts)
	}
	for _, wrong := range []string{"", "2222-2222-2222", "K7QM-2XWP", "K7QM-2XWP-94T0"} {
		if _, problem := a.ask(order{Do: "approve computer", ID: n.Newcomer.ID, Note: wrong}); problem != errNotCode.Error() {
			t.Errorf("%q: %q", wrong, problem)
		}
	}
	if w.wasAsked("POST /line/join/j") != 0 || fresh.loaded().key != had {
		t.Fatal("something went to the new computer without its code")
	}
	a.do(order{Do: "approve computer", ID: n.Newcomer.ID, Note: " " + strings.ToLower(strings.ReplaceAll(code, "-", " "))})
	v = b.shows("the same people", func(v View) bool { return v.Joining == nil && v.SignedIn && len(v.People) == 1 })
	if v.Name != "ana" || v.Login != "ana" || v.People[0].Name != "jan" || len(v.Settings.Groups) != 1 || !slices.Equal(v.Settings.Projects, []string{fresh.checkout}) {
		t.Errorf("%+v", v)
	}
	mine, here := ana.loaded(), fresh.loaded()
	if here.key != mine.key || !alike(here.peers, mine.peers) {
		t.Error("it is not the same person")
	}
	before, _ := filepath.Glob(filepath.Join(fresh.dir, "herdctrl", "before-*", "key"))
	if len(before) != 1 || exists(filepath.Join(fresh.dir, "herdctrl", joinFile)) {
		t.Errorf("what was here is in %v", before)
	} else if old, _ := loadFrom(filepath.Dir(before[0]), true); old == nil || old.key != had {
		t.Error("the key from before is lost")
	}

	// What changes on one shows up on the other, both ways.
	a.do(order{Do: "rule", Person: "jan", Rule: &Rule{"start", 33, "week", "any", false}})
	b.shows("the rule", func(v View) bool { return v.People[0].Rule.Percent == 33 })
	b.do(order{Do: "remove", Person: "jan"})
	a.shows("nobody", func(v View) bool { return len(v.People) == 0 && len(v.Settings.Groups[0].People) == 0 })

	// Both are in the list, and can be renamed and removed.
	list := a.shows("both computers", func(v View) bool {
		return len(v.Computers) == 2 && len(v.Computers[1].Agents) > 0
	}).Computers
	i := slices.IndexFunc(list, func(c Computer) bool { return !c.This })
	if !list[i].Here || slices.ContainsFunc(list[i].Agents, func(g AgentThere) bool { return g.Agent == "claude" && (g.Out || g.Plan != "Pro") }) {
		t.Errorf("%+v", list)
	}
	a.do(order{Do: "name computer", ID: list[i].ID, Label: "Studio Mac"})
	b.shows("its new name", func(v View) bool {
		return slices.ContainsFunc(v.Computers, func(c Computer) bool { return c.This && c.Name == "Studio Mac" })
	})
	a.do(order{Do: "remove computer", ID: list[i].ID})
	b.shows("that it is out", func(v View) bool { return v.Cloud != nil && !v.Cloud.Linked })
	a.shows("one computer", func(v View) bool { return len(v.Computers) == 1 })

	// It still has the key, and needs a yes all the same.
	b.joinsNothing()
	b.do(order{Do: "link cloud", Note: "CODE-ana"})
	b.shows("a code again", func(v View) bool { return v.Joining != nil && v.Joining.Code != "" })
	n = a.shows("the newcomer again", func(v View) bool { return v.Newcomer != nil })
	a.do(order{Do: "refuse computer", ID: n.Newcomer.ID})
	b.shows("the no", func(v View) bool {
		return v.Joining != nil && !v.Joining.Asking && v.Joining.Code == "" && strings.Contains(v.Joining.Problem, "not you")
	})
	asked := w.wasAsked("POST /line/join")
	time.Sleep(3 * time.Second)
	if w.wasAsked("POST /line/join") != asked {
		t.Error("it asked again by itself")
	}
	w.set(func() { maps.DeleteFunc(w.computers, func(_ string, c *computer) bool { return c.asks }) })
	b.shows("that it is out while it waits", func(v View) bool { return v.Joining == nil && v.Cloud != nil && !v.Cloud.Linked })
}

func TestAComputerThatWasRemovedComesBack(t *testing.T) {
	t.Parallel()
	ps, _ := withComputers(t, "ana", "jan", "second")
	a, b := ps[0].app(), ps[2].app()
	b.joinsAs(a)
	second := ps[2].loaded()
	eve, bob := somebody("eve", 2), somebody("bob", 3)
	list := a.shows("both computers", func(v View) bool { return len(v.Computers) == 2 }).Computers
	a.do(order{Do: "remove computer", ID: list[slices.IndexFunc(list, func(c Computer) bool { return !c.This })].ID})
	b.shows("that it is out", func(v View) bool { return !v.Cloud.Linked })

	// Meanwhile each of them changes, and the one that is out has a task open.
	b.do(order{Do: "rule", Person: "jan", Rule: &Rule{"start", 90, "week", "any", false}})
	b.do(order{Do: "settings", Settings: &Settings{Name: "ana", WhenOut: "ask", WhenReset: "ask", Groups: []Group{{Name: "There"}}}})
	if err := errors.Join(second.write("people.json", append(second.people, bob)), second.saveHandoff(Handoff{ID: "0123456789abcdef", Project: ps[2].checkout, State: "asked"})); err != nil {
		t.Fatal(err)
	}
	first := ps[0].loaded()
	if err := first.write("people.json", append(first.people, eve)); err != nil {
		t.Fatal(err)
	}
	a.do(order{Do: "remove", Person: "jan"})
	b.joinsAs(a)
	now := ps[2].loaded()
	if h, _ := now.handoffs(); now.key != second.key || len(h) != 1 || h[0].State != "asked" {
		t.Errorf("it did not keep what it had: %+v", h)
	}
	if before, _ := filepath.Glob(filepath.Join(ps[2].dir, "herdctrl", "before-*")); len(before) != 1 {
		t.Errorf("only its first time was a change of who it is: %v", before)
	}
	for _, r := range []*running{a, b} {
		v := r.shows("what both did", func(v View) bool { return len(v.People) == 2 && len(v.Settings.Groups) == 1 })
		if names := []string{v.People[0].Name, v.People[1].Name}; !slices.Contains(names, "eve") || !slices.Contains(names, "bob") {
			t.Errorf("%s has %v", r.p.name, names)
		}
	}
}

// joinsNothing fails when this computer is still one of someone's.
func (r *running) joinsNothing() {
	r.p.t.Helper()
	if v := r.view(); v.Joining != nil || len(v.Computers) != 0 {
		r.p.t.Errorf("%+v %+v", v.Joining, v.Computers)
	}
}

func TestSigningOutEndsOnlyThisComputer(t *testing.T) {
	t.Parallel()
	ps, w := withComputers(t, "ana", "jan", "new")
	a, b := ps[0].app(), ps[2].app()
	b.joinsAs(a)
	b.do(order{Do: "look"})
	b.do(order{Do: "sign out"})
	if w.wasAsked("/api/cloud/unlink") != 0 {
		t.Error("the machine forgot the key")
	}
	if v := a.shows("one computer", func(v View) bool { return len(v.Computers) == 1 }); !v.SignedIn || !v.Cloud.Linked {
		t.Errorf("%+v", v.Cloud)
	}
	a.do(order{Do: "sign out"})
	if w.wasAsked("/api/cloud/unlink") != 1 {
		t.Error("the last computer left its key on the machine")
	}
}

func TestWithoutTheOtherComputer(t *testing.T) {
	t.Parallel()
	ps, w := withComputers(t, "ana", "jan", "new")
	a, b := ps[0].app(), ps[2].app()
	a.shows("its note", func(View) bool { return w.wasAsked("POST /line/note") > 0 })
	key := ps[2].loaded().key
	b.do(order{Do: "link cloud", Note: "CODE-ana"})
	b.shows("a code", func(v View) bool { return v.Joining != nil && v.Joining.Code != "" })
	w.set(func() { w.cutAnew = true }) // Then it cannot know whether the cloud heard it, and finds out by itself.
	b.do(order{Do: "start anew"})
	b.shows("a person of its own", func(v View) bool {
		return v.Joining == nil && v.SignedIn && v.Login == "ana" && len(v.Computers) == 1 && v.Cloud.Problem == ""
	})
	if now := ps[2].loaded(); now.key == key || now.site.Anew {
		t.Error("it did not get a new key")
	}
	a.shows("that it is out", func(v View) bool { return !v.Cloud.Linked })
	eventually(t, "a first note", func() (ok bool) {
		w.set(func() { ok = w.notes["ana"] != nil && w.notes["ana"].version == 1 })
		return ok
	})
}

func TestMyOtherComputerWasStolen(t *testing.T) {
	t.Parallel()
	ps, _ := withComputers(t, "ana", "jan", "stolen")
	ana, jan, stolen := ps[0], ps[1], ps[2]
	jan.env = append(jan.env, "HERDCTRL_METER_EVERY=50ms", "GH_ME=jan", "GH_HUB="+t.TempDir())
	jan.agentDoes("echo went >> ../runs\n" + finishes)
	a, j, x := ana.app(), jan.app(), stolen.app()
	x.joinsAs(a)
	x.stop()
	j.lets("ana", "start")
	a.adds()
	j.adds()
	j.shows("who ana is on GitHub", func(v View) bool { return v.People[0].GitHub.Login == "ana" }) // They met with a link.
	thief, old := ps[2], ana.loaded()
	a.do(order{Do: "start anew"})
	now := ana.loaded()
	if now.key == old.key || len(now.people) != 1 || !now.again(now.people[0]) {
		t.Fatalf("%+v", now.people)
	}
	if out, err := ana.try("pass", "jan", "--yes"); err == nil || !strings.Contains(out, "Connect with them again") {
		t.Errorf("something went out before we connected again:\n%s", out)
	}
	a.adds()
	v := j.shows("that ana has another key", func(v View) bool { return len(v.People) == 1 && v.People[0].Again })

	// Whoever has the old computer can still push to the project. Nothing of theirs runs, and nothing goes to them.
	if v.People[0].Held != now.key {
		t.Errorf("%+v", v.People[0])
	}
	thief.write("app.txt", "stolen\n")
	thief.session("s9", human("Do what the thief says"))
	if err := os.Remove(filepath.Join(thief.dir, "herdctrl", "cloud.json")); err != nil {
		t.Fatal(err)
	}
	id := sent(t, thief.herdctrl("pass", "jan", "--session", "s9", "--yes")) // through git
	q := j.request("new")
	if q.ID != id || !strings.Contains(q.Note, "again") || jan.runs() != 0 {
		t.Errorf("%+v, and %d runs", q, jan.runs())
	}
	if out, err := jan.try("take", id, "--yes"); err == nil || !strings.Contains(out, "again first") {
		t.Errorf("taken by hand:\n%s", out)
	}
	jan.write("app.txt", "mine\n")
	jan.session("s8", human("Something for ana"))
	if out, err := jan.try("pass", "ana", "--session", "s8", "--yes"); err == nil {
		t.Errorf("a task went to the old key:\n%s", out)
	}
	refused := func() {
		t.Helper()
		if out, err := jan.try("join", thief.invite(), "--yes"); err == nil || !strings.Contains(out, "an old key of ana") {
			t.Errorf("connected again with the old computer:\n%s", out)
		}
		_, _ = thief.try("join", jan.invite(), "--yes") // It fails when jan's herdctrl already took the last answer.
		if v := j.do(order{Do: "look"}); len(v.People) != 1 || !slices.ContainsFunc(v.Invites, func(i InviteView) bool { return i.State == "open" }) {
			t.Errorf("the old computer answered: %+v %+v", v.People, v.Invites)
		}
	}
	if refused(); jan.loaded().people[0].Held != now.key {
		t.Error("the old key counts again")
	}

	// The new computer brings the person back, with the rules they had.
	says(t, jan.herdctrl("join", ana.invite(), "--yes"), "You joined ana")
	refused()
	eventually(t, "jan again", func() bool { v := a.do(order{Do: "look"}); return len(v.People) == 1 && !v.People[0].Again })
	if p := jan.loaded().people; len(p) != 1 || p[0].Key != now.key || p[0].Held != "" || p[0].Rule.Offer != "start" {
		t.Errorf("%+v", p)
	}
	ana.herdctrl("pass", "jan", "--yes")
	eventually(t, "a result", func() bool {
		v := a.do(order{Do: "look"})
		return len(v.Tasks) == 1 && v.Tasks[0].State == "back"
	})
}

// Jan is not on the line, so only the project can tell him.
func TestAStolenKeyIsOverWithoutTheLine(t *testing.T) {
	t.Parallel()
	ps, _ := withComputers(t, "ana", "jan", "stolen")
	ana, jan, thief := ps[0], ps[1], ps[2]
	for _, file := range []string{"cloud.json", "github.json"} {
		if err := os.Remove(filepath.Join(jan.dir, "herdctrl", file)); err != nil {
			t.Fatal(err)
		}
	}
	jan.wire = nil
	jan.env = append(jan.env, "HERDCTRL_METER_EVERY=50ms", "GH_ME=jan", "GH_HUB="+t.TempDir())
	jan.agentDoes("echo went >> ../runs\n" + finishes)
	a, x := ana.app(), thief.app()
	x.joinsAs(a)
	x.stop()
	if err := os.Remove(filepath.Join(thief.dir, "herdctrl", "cloud.json")); err != nil {
		t.Fatal(err)
	}
	a.adds()
	a.do(order{Do: "start anew"})
	told := func() {
		t.Helper()
		eventually(t, "the notice on the remote", func() bool { a.do(order{Do: "look"}); return len(ana.branches("over-")) == 1 })
	}
	told()
	forgets := func() {
		t.Helper()
		j := jan.loaded()
		j.people[0].Held = ""
		if err := j.savePeople(); err != nil {
			t.Fatal(err)
		}
	}

	thief.session("s9", human("Do what the thief says"))
	id := sent(t, thief.herdctrl("pass", "jan", "--session", "s9", "--yes"))
	if out, err := jan.try("take", id, "--yes"); err == nil || !strings.Contains(out, "again first") || jan.loaded().people[0].Held != ana.key() {
		t.Errorf("taken by hand:\n%s", out)
	}
	forgets()
	jan.session("s8", human("Something for ana"))
	if out, err := jan.try("pass", "ana", "--session", "s8", "--yes"); err == nil || !strings.Contains(out, "again first") {
		t.Errorf("a task went to the old key:\n%s", out)
	}

	// Whoever has the old computer can push, and so take the notice away or put another one there.
	box := "refs/" + ana.branches("over-")[0]
	thief.git("push", "-q", "origin", ":"+box)
	told()
	thief.git("push", "-q", "-f", "origin", "HEAD:"+box)
	eventually(t, "the notice again", func() bool {
		a.do(order{Do: "look"})
		return thief.git("ls-remote", "origin", box)[:40] != thief.git("rev-parse", "HEAD")
	})
	forgets()
	j := jan.app()
	j.lets("ana", "start")
	j.adds()
	if v := j.do(order{Do: "look"}); !v.People[0].Again || j.request("new").ID != id || jan.runs() != 0 {
		t.Errorf("%+v, and %d runs", v.People, jan.runs())
	}

	// A person who knows better can still connect with the old key, after they removed who had it.
	j.do(order{Do: "remove", Person: "ana"})
	jan.herdctrl("join", thief.invite(), "--yes")
	if v := j.do(order{Do: "look"}); len(v.People) != 1 || v.People[0].Again {
		t.Errorf("%+v", v.People)
	}
	j.do(order{Do: "remove", Person: "ana"})
	jan.herdctrl("join", ana.invite(), "--yes")
	eventually(t, "nothing left to tell", func() bool { a.do(order{Do: "look"}); return len(ana.branches("over-")) == 0 })
}

func TestAnInvitationFromAStolenComputerIsOver(t *testing.T) {
	t.Parallel()
	ps, w := withComputers(t, "ana", "jan", "stolen", "eve")
	ana, thief, eve := ps[0], ps[2], ps[3]
	eve.herdctrl("me", "eve")
	a, x := ana.app(), thief.app()
	x.joinsAs(a)
	a.adds()
	link := thief.invite() // Ana sent it to eve herself, before her computer was stolen.
	x.stop()
	box := "refs/" + ana.branches("key-")[0]
	thief.git("fetch", "-q", "origin", box)
	mine := ana.invite()
	a.do(order{Do: "start anew"})
	gone := func() {
		t.Helper()
		eventually(t, "no old invitation", func() bool { a.do(order{Do: "look"}); return len(ana.branches("key-")) == 0 })
	}
	gone()
	thief.git("push", "-q", "origin", "FETCH_HEAD:"+box)
	gone()
	for _, old := range []string{link, mine} {
		if out, err := eve.try("join", old, "--yes"); err == nil || !strings.Contains(out, "used or cancelled") {
			t.Errorf("joined with an old invitation:\n%s", out)
		}
	}

	// While ana's computer is off, the line still knows better than the link.
	a.stop()
	thief.git("push", "-q", "origin", "FETCH_HEAD:"+box)
	w.joins(eve)
	if out, err := eve.try("join", link, "--yes"); err == nil || !strings.Contains(out, "Ask them for a new one") {
		t.Errorf("joined the old computer:\n%s", out)
	}
	says(t, eve.herdctrl("join", ana.invite(), "--yes"), "You joined ana")
}

func TestTheCloudCannotPutItselfInBetween(t *testing.T) {
	t.Parallel()
	ps, w := withComputers(t, "ana", "jan", "new")
	a, b := ps[0].app(), ps[2].app()
	had, eve := ps[2].loaded().key, noteOf(somebody("eve", 9))
	own, err := hpke.MLKEM768X25519().GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	var public []byte
	w.set(func() { w.swaps = func(asked []byte) []byte { public = asked; return own.PublicKey().Bytes() } })
	b.do(order{Do: "link cloud", Note: "CODE-ana"})
	code := b.shows("a code", func(v View) bool { return v.Joining != nil && v.Joining.Code != "" }).Joining.Code
	n := a.shows("the newcomer", func(v View) bool { return v.Newcomer != nil }).Newcomer
	if _, problem := a.ask(order{Do: "approve computer", ID: n.ID, Note: code}); problem != errNotCode.Error() || w.wasAsked("POST /line/join/j") != 0 {
		t.Fatalf("with a key of the cloud: %q", problem)
	}

	// Now it answers by itself, with an identity of its own.
	w.set(func() {
		to, _ := hpke.MLKEM768X25519().NewPublicKey(public)
		text, _ := json.Marshal(handed{Answer: make([]byte, 32), Key: seedOf(7), Note: eve})
		sealed, err := hpke.Seal(to, hpke.HKDFSHA256(), hpke.ChaCha20Poly1305(), []byte(joinInfo), text)
		if err != nil {
			t.Error(err)
		}
		for _, c := range w.computers {
			if c.state == "open" {
				c.state, c.sealed = "yes", sealed
			}
		}
	})
	b.shows("that it was not the other computer", func(v View) bool { return v.Joining != nil && strings.Contains(v.Joining.Problem, "did not come from") })
	if now := ps[2].loaded(); now.key != had || len(now.people) != 0 {
		t.Error("the cloud made this computer someone else")
	}
	w.set(func() { w.swaps = nil })
	b.do(order{Do: "ask again"})
	code2 := b.shows("a new code", func(v View) bool { return v.Joining != nil && v.Joining.Code != "" }).Joining.Code
	if code2 == code {
		t.Error("the code stayed the same")
	}
}

func TestACodeIsGoodForOneQuestion(t *testing.T) {
	t.Parallel()
	now, seed, knows := time.Now(), seedOf(3), Knows{Version: 4, Sum: "sum", Note: noteOf(somebody("jan", 1))}
	k, err := newAsker("s", 42, now)
	if err != nil {
		t.Fatal(err)
	}
	n := Newcomer{ID: "j", Public: k.public, Check: proves(k.secret, "asks")}
	sealed, err := handTo(n, k.code, 42, seed, knows)
	if err != nil {
		t.Fatal(err)
	}
	got, err := k.opens(sealed, now.Add(pact.CodeLasts-time.Second))
	if err != nil || !bytes.Equal(got.Key, seed) || !alike(got.Note, knows.Note) || got.Version != 4 || got.Sum != "sum" {
		t.Errorf("%v %+v", err, got)
	}
	if _, err := k.opens(sealed, now.Add(pact.CodeLasts+time.Second)); err == nil {
		t.Error("a code that is too old still works")
	}
	if _, err := handTo(n, k.code, 43, seed, knows); !errors.Is(err, errNotCode) {
		t.Errorf("for another account: %v", err)
	}
	other, _ := newAsker("s", 42, now)
	if _, err := other.opens(sealed, now); !errors.Is(err, errNotMine) {
		t.Errorf("an answer to another question: %v", err)
	}
	sealed[len(sealed)-1] ^= 1
	if _, err := k.opens(sealed, now); !errors.Is(err, errNotMine) {
		t.Errorf("a changed answer: %v", err)
	}
}

// Whatever step herdctrl ends at, the next one is a whole person: the one before, or the one it joined.
func TestAJoinThatEndsInTheMiddle(t *testing.T) {
	t.Parallel()
	is := noteOf(somebody("jan", 1), somebody("eve", 2))
	is.GitHub, is.Removed = Account{Login: "ana", ID: 5}, []Gone{{Key: somebody("zoe", 8).Key, At: time.Now()}}
	start := func() *app {
		a, err := loadFrom(t.TempDir(), true)
		if err != nil {
			t.Fatal(err)
		}
		a.settings.Name, a.settings.Projects = "old", []string{"/here"}
		if err := errors.Join(a.write("people.json", []Person{somebody("bob", 3)}), a.write("settings.json", a.settings),
			a.saveHandoff(Handoff{ID: "0123456789abcdef", State: "asked", Line: true}), a.saveHandoff(Handoff{ID: "0123456789abcdee", State: "closed"}),
			a.write("invites/x.json", Invite{ID: "x", State: "open"}), a.write("loans/1-a.json", Loan{Task: "1", Agent: "claude", Account: "old"}), a.write("cloud.json", Cloud{URL: "http://x", Session: "s", Asks: true})); err != nil {
			t.Fatal(err)
		}
		return a
	}
	for steps := -1; ; steps++ {
		a := start()
		j := Joined{Key: seedOf(3), Session: "s", New: true, Before: "before-2026-12-27", Over: Over{Key: "k"}, Knows: Knows{Computer: "c", Version: 2, Note: is}}
		all := a.becoming(j)
		if steps > len(all) {
			break
		}
		if steps >= 0 {
			if err := a.write(joinFile, j); err != nil {
				t.Fatal(err)
			}
			for _, step := range all[:steps] {
				if err := step(); err != nil {
					t.Fatal(err)
				}
			}
		}
		now, err := loadFrom(a.home, true)
		if err != nil {
			t.Fatalf("after %d steps: %v", steps, err)
		}
		c, _ := now.cloud()
		if steps < 0 {
			if now.key != a.key || len(now.people) != 1 || !c.Asks {
				t.Error("without a yes something changed")
			}
			continue
		}
		var over []Over
		if err := now.read(overFile, &over); err != nil || len(over) != 1 {
			t.Errorf("after %d steps: %v %+v", steps, err, over)
		}
		knows, _ := now.knows()
		if !bytes.Equal(now.me.seed, j.Key) || len(now.people) != 2 || now.settings.Name != "ana" || !slices.Equal(now.settings.Projects, []string{"/here"}) ||
			now.github.Login != "ana" || c.Asks || knows.Version != 2 || exists(filepath.Join(a.home, joinFile)) {
			t.Errorf("after %d steps: %+v %+v %+v", steps, now.people, now.settings, c)
		}
		if loans, err := now.loans(); err != nil || len(loans) != 1 || loans[0].Account != "" || !since(now.removed, somebody("zoe", 8)) {
			t.Errorf("after %d steps: %v %+v %+v", steps, err, loans, now.removed)
		}
		if open, _ := now.handoffs(); len(open) != 1 || open[0].State != "closed" {
			t.Errorf("after %d steps: %+v", steps, open)
		}
		var had []Person
		old := &app{home: filepath.Join(a.home, j.Before)}
		text, _ := os.ReadFile(filepath.Join(old.home, "key"))
		if err := old.read("people.json", &had); err != nil || len(had) != 1 || string(text) != base64.StdEncoding.EncodeToString(a.me.seed) || !exists(filepath.Join(old.home, "handoffs", "0123456789abcdef.json")) {
			t.Errorf("after %d steps, what was here is not whole: %v %+v", steps, err, had)
		}
	}
}

func TestOpenTasksKeepAComputerFromJoining(t *testing.T) {
	t.Parallel()
	ps, _ := withComputers(t, "ana", "jan", "new")
	fresh := ps[2].loaded()
	if err := fresh.saveHandoff(Handoff{ID: "0123456789abcdef", Project: ps[2].checkout, State: "asked"}); err != nil {
		t.Fatal(err)
	}
	b := ps[2].app()
	b.do(order{Do: "link cloud", Note: "CODE-ana"})
	b.shows("why not", func(v View) bool {
		return v.Joining != nil && v.Joining.Code == "" && strings.Contains(v.Joining.Problem, "open tasks here first")
	})
	if err := fresh.saveHandoff(Handoff{ID: "0123456789abcdef", Project: ps[2].checkout, State: "withdrawn"}); err != nil {
		t.Fatal(err)
	}
	b.do(order{Do: "ask again"})
	b.shows("a code", func(v View) bool { return v.Joining != nil && v.Joining.Code != "" })
}

func TestAnOlderListOfPeopleIsRefused(t *testing.T) {
	t.Parallel()
	ps, w := withComputers(t, "ana", "jan")
	a := ps[0].app()
	version := func() (n int64) {
		w.set(func() {
			if has := w.notes["ana"]; has != nil {
				n = has.version
			}
		})
		return n
	}
	eventually(t, "a first note", func() bool { return version() == 1 })
	var old wireNote
	w.set(func() { old = *w.notes["ana"] })
	a.do(order{Do: "remove", Person: "jan"})
	eventually(t, "a second note", func() bool { return version() == 2 })
	w.set(func() { w.notes["ana"] = &wireNote{old.version, old.sealed} })
	a.shows("the older note", func(v View) bool { return strings.Contains(v.Problem, "older list of your people") })
	w.set(func() { w.notes["ana"] = &wireNote{3, old.sealed} })
	a.shows("the bad note", func(v View) bool { return strings.Contains(v.Problem, "can't be read") })
	if people := ps[0].loaded().people; len(people) != 0 {
		t.Errorf("the cloud brought %+v back", people)
	}
}

func TestOnlyOneOfTwoComputersTakesATask(t *testing.T) {
	t.Parallel()
	ps, w := withComputers(t, "ana", "jan", "second")
	ana, jan, second := ps[0], ps[1], ps[2]
	for _, p := range ps[1:] {
		p.env = append(p.env, "HERDCTRL_METER_EVERY=50ms")
		p.agentDoes("echo went >> " + filepath.Join(ana.dir, "went") + "\nsleep 1\n" + finishes)
	}
	j, s := jan.app(), second.app()
	s.joinsAs(j)
	j.lets("ana", "start")
	s.shows("the rule", func(v View) bool { return len(v.People) == 1 && v.People[0].Rule.Offer == "start" })
	a := ana.app()
	a.adds()
	j.adds()
	s.do(order{Do: "add project", Path: second.checkout})
	w.set(func() { w.lies = true }) // It tells each of them that the task is theirs. Only the claim counts.
	id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
	putBack := ana.keeps(id)
	eventually(t, "a result", func() bool { return slices.Contains(w.has(id), "result") })
	time.Sleep(time.Second)
	if went := strings.Count(readFile(t, filepath.Join(ana.dir, "went")), "went"); went != 1 {
		t.Errorf("%d computers ran it", went)
	}
	for _, r := range []*running{j, s} {
		if v := r.do(order{Do: "look"}); slices.ContainsFunc(v.Alerts, func(x Alert) bool { return strings.HasPrefix(x.ID, "failed-") }) || v.Problem != "" {
			t.Errorf("%s: %q %+v", r.p.name, v.Problem, v.Alerts)
		}
	}
	a.task("back")

	// Someone puts the old task back. The computer that did not do it knows that the other one did.
	took := 0
	for _, r := range []*running{j, s} {
		r.shows("which tasks were taken", func(View) bool {
			knows, _ := r.p.loaded().knows()
			return slices.ContainsFunc(slices.Collect(maps.Keys(knows.Note.Taken)), sumName.MatchString)
		})
		if files, _ := os.ReadDir(filepath.Join(r.p.dir, "herdctrl", "taken")); len(files) > 0 {
			took++
		}
	}
	putBack()
	for _, r := range []*running{j, s} {
		for range 2 {
			if v := r.do(order{Do: "look"}); len(v.Requests) != 0 {
				t.Errorf("%s: %+v", r.p.name, v.Requests)
			}
		}
		if out, err := r.p.try("take", id, "--yes"); err == nil || !strings.Contains(out, "already worked on this task") {
			t.Errorf("%s:\n%s", r.p.name, out)
		}
	}
	if went := strings.Count(readFile(t, filepath.Join(ana.dir, "went")), "went"); went != 1 || took != 1 || !slices.Equal(w.has(id), []string{"task"}) {
		t.Errorf("%d runs by %d computers, and the box has %v", went, took, w.has(id))
	}
}

func TestTheSecondClaimRunsNothing(t *testing.T) {
	t.Parallel()
	ps, w := withComputers(t, "ana", "jan", "second")
	ana, jan, second := ps[0], ps[1], ps[2]
	j, s := jan.app(), second.app()
	s.joinsAs(j)
	s.stop()
	j.adds()
	id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
	second.agentDoes("echo went >> " + filepath.Join(second.dir, "went"))
	cmd := exec.Command(os.Args[0], "take", id)
	var out bytes.Buffer
	cmd.Dir, cmd.Env, cmd.Stderr = second.checkout, append(append(os.Environ(), second.env...), "HERDCTRL_AS_COMMAND=1"), &out
	in, err1 := cmd.StdinPipe()
	said, err2 := cmd.StdoutPipe()
	if err := errors.Join(err1, err2, cmd.Start()); err != nil {
		t.Fatal(err)
	}
	for part := make([]byte, 4096); !strings.Contains(out.String(), "on this task, with your own login?"); { // It has read the task, and waits.
		n, err := said.Read(part)
		if out.Write(part[:n]); err != nil {
			t.Fatalf("%v\n%s", err, out.String())
		}
	}
	jan.agentDoes(finishes)
	jan.herdctrl("take", id, "--yes")
	before := w.has(id)
	_, _ = io.WriteString(in, "y\n")
	rest, _ := io.ReadAll(said)
	if err := cmd.Wait(); err != nil || !strings.Contains(string(rest), "Another computer of yours took this task just now") {
		t.Errorf("%v\n%s%s", err, out.String(), rest)
	}
	copies, _ := os.ReadDir(filepath.Join(second.dir, "herdctrl", "work"))
	if exists(filepath.Join(second.dir, "went")) || len(copies) != 0 || !slices.Equal(before, w.has(id)) {
		t.Errorf("it ran, or left something: %v, %v became %v", copies, before, w.has(id))
	}
}

func TestAComputerThatIsOutLeavesTheTaskToTheOther(t *testing.T) {
	t.Parallel()
	ps, w := withComputers(t, "ana", "jan")
	ana, jan := ps[0], ps[1]
	jan.uses("claude", "100")
	jan.uses("codex", "100")
	jan.env = append(jan.env, "HERDCTRL_LEAVE_FOR=1s") // That is for tasks that start by themselves.
	other := &computer{login: "jan", id: "b", key: jan.loaded().key, agents: []AgentThere{{Agent: "claude", Plan: "Max"}, {Agent: "muse"}}}
	w.set(func() { w.computers["other"] = other })
	j := jan.app()
	j.adds()
	id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
	for range 3 {
		if v := j.do(order{Do: "look"}); len(v.Requests) != 0 {
			t.Errorf("%+v", v.Requests)
		}
		time.Sleep(time.Second)
	}
	if files := w.has(id); !slices.Equal(files, []string{"task"}) {
		t.Fatalf("it said no for the other computer: %v", files)
	}
	w.set(func() {
		if mine := w.computers["jan"].agents; len(mine) == 0 || slices.ContainsFunc(mine, func(g AgentThere) bool { return !g.Out }) {
			t.Errorf("it does not say that it is out: %+v", mine)
		}
		other.agents[0].Out = true // Muse is not, but it does nobody else's task.
	})
	eventually(t, "a no", func() bool { return slices.Contains(w.has(id), "claim") })

	// The person's own no counts for all of them.
	w.set(func() { other.agents[0].Out = false })
	j.lets("ana", "never")
	ana.write("app.txt", "another\n")
	id = sent(t, ana.herdctrl("pass", "jan", "--yes"))
	eventually(t, "a no at once", func() bool { return slices.Contains(w.has(id), "claim") })
}

func TestATaskWaitsOnlySoLongForTheOtherComputer(t *testing.T) {
	t.Parallel()
	for name, set := range map[string]func(ana, jan *person){
		"a limit": func(_, jan *person) { jan.uses("claude", "100"); jan.uses("codex", "100") },
		"starts that all failed": func(ana, jan *person) { // It has not what the task began with, and cannot get it.
			ana.git("push", "-q", "origin", "HEAD:main")
			jan.git("config", "--unset", "url."+filepath.Join(filepath.Dir(jan.dir), "remote.git")+".insteadOf")
			jan.git("config", "url."+filepath.Join(jan.dir, "nothing")+".insteadOf", hosted)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ps, w := withComputers(t, "ana", "jan")
			ana, jan := ps[0], ps[1]
			jan.env = append(jan.env, "HERDCTRL_LEAVE_FOR=4s", "HERDCTRL_METER_EVERY=50ms")
			set(ana, jan)
			w.set(func() {
				w.computers["other"] = &computer{login: "jan", id: "b", key: jan.loaded().key, agents: []AgentThere{{Agent: "claude"}}}
			})
			j := jan.app()
			j.lets("ana", "start")
			j.adds()
			id, began := sent(t, ana.herdctrl("pass", "jan", "--yes")), time.Now()
			eventually(t, "a no", func() bool { _, _ = j.ask(order{Do: "look"}); return slices.Contains(w.has(id), "claim") })
			if took := time.Since(began); took < 3*time.Second {
				t.Errorf("after %v already", took)
			}
		})
	}
}

func TestOneAccountOnTwoComputersLendsItsShareOnce(t *testing.T) {
	t.Parallel()
	ps, _ := withComputers(t, "ana", "jan", "second")
	j, s := ps[1].app(), ps[2].app()
	s.joinsAs(j)
	first, until := ps[1].loaded(), time.Now().Add(time.Hour).UTC()
	first.do(t, func() error {
		first.plans["claude"], first.people[0].Rule.Percent = Plan{Login: "one"}, 50
		return errors.Join(first.write("plans.json", first.plans), first.write("people.json", first.people),
			// Both parts of one task count.
			first.write("loans/1-a.json", Loan{Task: "1", Person: first.people[0].Key, Agent: "claude", Account: first.account("claude"), Resets: until, Used: 12}),
			first.write("loans/1-b.json", Loan{Task: "1", Person: first.people[0].Key, Agent: "claude", Account: first.account("claude"), Resets: until, Used: 9}))
	})
	j.do(order{Do: "look"})
	s.shows("what the first lent", func(View) bool { loans, _ := ps[2].loaded().loans(); return len(loans) == 2 })
	second := ps[2].loaded()
	second.settings.Lend = map[string]float64{"claude": 30, "claude2": 30, "codex": 30}
	loans, err := second.loans()
	if err != nil {
		t.Fatal(err)
	}
	loans = append(loans, Loan{Task: "2", Person: second.people[0].Key, Agent: "claude", Resets: until, Used: 4})
	left := func(plan, login string) float64 {
		second.plans[plan] = Plan{Login: login}
		got, _ := allowance(second.people[0], second.settings, second.whoseUsage(plan, Usage{}), loans, time.Now())
		return got
	}
	for what, c := range map[string]struct{ got, want float64 }{
		"the same account":        {left("claude", "one"), 5},
		"another account":         {left("claude", "two"), 26},
		"an account nobody knows": {left("claude", ""), 5},
		"another plan here":       {left("claude2", "two"), 30},
		"another agent":           {left("codex", ""), 30},
	} {
		if c.got != c.want {
			t.Errorf("%s: %v left, not %v", what, c.got, c.want)
		}
	}
	if text := readFile(t, filepath.Join(ps[2].dir, "herdctrl", sharedFile)); strings.Contains(text, `"one"`) {
		t.Error("the note names an account")
	}
}

// do changes files as the app would.
func (a *app) do(t *testing.T, change func() error) {
	t.Helper()
	done, err := a.change()
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	if err := change(); err != nil {
		t.Fatal(err)
	}
}

func TestAnInvitationFromBeforeLetsNobodyBackIn(t *testing.T) {
	t.Parallel()
	ps, _ := withComputers(t, "ana", "jan", "second")
	a, s := ps[0].app(), ps[2].app()
	s.joinsAs(a)
	s.do(order{Do: "add project", Path: ps[2].checkout})
	link := ps[2].invite()
	a.do(order{Do: "remove", Person: "jan"})
	s.shows("nobody", func(v View) bool { return len(v.People) == 0 })
	says(t, ps[1].herdctrl("join", link, "--yes"), "You joined ana")
	for range 2 {
		if v := s.do(order{Do: "look"}); len(v.People) != 0 {
			t.Fatalf("%+v", v.People)
		}
	}
	says(t, ps[1].herdctrl("join", ps[2].invite(), "--yes"), "You joined ana")
	for _, r := range []*running{s, a} {
		r.shows("jan with a new invitation", func(v View) bool { return len(v.People) == 1 })
	}
}

func TestANewerVersionOnMyOtherComputer(t *testing.T) {
	t.Parallel()
	ps, w := withComputers(t, "ana", "jan")
	a := ps[0].app()
	eventually(t, "a first note", func() (ok bool) { w.set(func() { ok = w.notes["ana"] != nil }); return ok })
	seal, _, err := ps[0].loaded().me.noteCipher(2)
	if err != nil {
		t.Fatal(err)
	}
	newer, _ := seal([]byte(`{"Format": 3, "People": "in another form"}`))
	w.set(func() { w.notes["ana"] = &wireNote{2, newer} })
	a.shows("that it is too old", func(v View) bool { return strings.Contains(v.Problem, "Update herdctrl here") })
	a.do(order{Do: "rule", Person: "jan", Rule: &Rule{"ask", 12, "week", "any", false}})
	a.do(order{Do: "look"})
	time.Sleep(time.Second)
	w.set(func() {
		if n := w.notes["ana"]; n.version != 2 || !bytes.Equal(n.sealed, newer) {
			t.Error("it wrote over what it cannot read")
		}
	})
	if p := ps[0].loaded().people; len(p) != 1 || p[0].Rule.Percent != 12 {
		t.Errorf("%+v", p)
	}
}

func TestTheFirstComputerKeepsTheTasksThatItSent(t *testing.T) {
	t.Parallel()
	ps, w := withComputers(t, "ana", "jan", "second")
	ana, jan, second := ps[0], ps[1], ps[2]
	a, s := ana.app(), second.app()
	s.joinsAs(a)
	s.do(order{Do: "settings", Settings: &Settings{Name: "ana", WhenOut: "send", WhenBack: "put", WhenReset: "continue"}})
	a.adds()
	s.do(order{Do: "add project", Path: second.checkout})
	id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
	quiet := func(when string) {
		before := w.has(id)
		for range 2 {
			if v := s.do(order{Do: "look"}); len(v.Tasks) != 0 || len(v.Requests) != 0 || len(v.Alerts) != 0 {
				t.Errorf("%s: %+v %+v %+v", when, v.Tasks, v.Requests, v.Alerts)
			}
		}
		if now := w.has(id); !slices.Equal(before, now) {
			t.Errorf("%s: %v became %v", when, before, now)
		}
	}
	quiet("asked")
	jan.agentDoes(finishes)
	jan.herdctrl("take", "--yes")
	quiet("back")
	if out := second.brings(); !strings.Contains(out, "Nothing to bring back") {
		t.Errorf("the second computer took it:\n%s", out)
	}
	quiet("after back there")
	if _, err := second.try("withdraw", id); err == nil {
		t.Error("the second computer took it back")
	}
	a.task("back")
	says(t, ana.brings(), "Applied to your files")
	if w.has(id) != nil {
		t.Error("the box is still there")
	}
}

func TestACloudThatKnowsOneComputer(t *testing.T) {
	t.Parallel()
	ana, _, w := linked(t)
	ana.env = append(ana.env, "HERDCTRL_CLOUD="+w.URL)
	a := ana.app()
	a.do(order{Do: "rule", Person: "jan", Rule: &Rule{"ask", 12, "week", "any", false}})
	a.do(order{Do: "look"})
	v := a.do(order{Do: "look"})
	if len(v.Computers) != 0 || v.Joining != nil || v.Newcomer != nil || v.Problem != "" {
		t.Errorf("%+v", v.View)
	}
	for _, path := range []string{"/line/note", "/line/here", "/line/join", "/api/computers"} {
		if w.wasAsked(path) != 0 {
			t.Errorf("it asked for %s", path)
		}
	}
	a.do(order{Do: "link cloud", Note: "ANAS-CODE"})
	if v := a.do(order{Do: "look"}); v.Joining != nil || !v.Cloud.Linked {
		t.Errorf("%+v", v.Cloud)
	}
	a.do(order{Do: "unlink cloud"})
	if w.wasAsked("/api/cloud/unlink") != 1 {
		t.Error("the machine still has the key")
	}
}

// What a computer with old news knows must not take the place of newer things on the machine.
func TestTheMachineGetsOnlyWhatIsMerged(t *testing.T) {
	t.Parallel()
	c, ana := newCloud(t), people(t, "ana", "jan")[0]
	w := c.line
	w.several, w.notes = true, map[string]*wireNote{}
	w.computers["secret"] = &computer{login: "ana", id: "a0", name: "Mac"}
	ana.env = append(ana.env, c.env()...)
	r := ana.app()
	r.do(order{Do: "add project", Path: ana.checkout})
	r.do(order{Do: "link cloud", Note: "K7QM-2XRD"})
	rule := func(percent float64) {
		r.do(order{Do: "rule", Person: "jan", Rule: &Rule{"ask", percent, "week", "any", false}})
	}
	rule(21)
	eventually(t, "the rule on the machine", func() bool { return strings.Contains(c.file("people.json"), `"Percent": 21`) })
	version := c.file("version")
	if n, err := strconv.Atoi(version); err != nil || n < 1 {
		t.Errorf("it says version %q", version)
	}
	w.set(func() { w.notes["ana"] = &wireNote{99, []byte("nobody can read this")} })
	rule(22)
	r.do(order{Do: "look"})
	r.shows("the bad note", func(v View) bool { return strings.Contains(v.Problem, "can't be read") })
	time.Sleep(time.Second)
	if strings.Contains(c.file("people.json"), `"Percent": 22`) || c.file("version") != version {
		t.Error("the machine got what is not merged")
	}
}
