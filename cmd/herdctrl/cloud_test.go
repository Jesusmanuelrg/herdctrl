package main

import (
	"crypto/ed25519"
	"crypto/hpke"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"herdctrl/internal/check"
	"herdctrl/internal/watch"
)

// cloud is the site and the machine behind it. It opens what the app seals, as the machine does.
type cloud struct {
	*httptest.Server
	sync.Mutex
	has     map[string][]byte
	repos   []string
	problem string // about the project
	me      string
	empty   bool // no plan there, so no machine
	line    *wire
	signer  ed25519.PrivateKey
	account int64 // whose machine it says that this is
	key     hpke.PrivateKey
	box     watch.Key // what the site gives to ask Boat with
	ran     []ran     // what Boat then says, or
	boat    int       // the error that it answers with
	busy    []bool    // what it heard about a plan that works here
}

type ran struct {
	Command, Mode string
	StartedAt     time.Time
}

// env leads herdctrl to this cloud, and to the key that signs for its machines.
func (c *cloud) env() []string {
	return []string{"HERDCTRL_CLOUD=" + c.URL, "HERDCTRL_BOAT=" + c.URL + "/boat", "HERDCTRL_CLOUD_SIGNER=" + base64.StdEncoding.EncodeToString(c.signer.Public().(ed25519.PublicKey))}
}

func newCloud(t *testing.T) *cloud {
	key, err := hpke.MLKEM768X25519().GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	c := &cloud{line: newWire(t), account: 7, key: key, box: watch.Key{Sandbox: "box", Key: "reads"}}
	_, c.signer, _ = ed25519.GenerateKey(nil)
	c.line.computers["secret"] = &computer{}
	c.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if strings.HasPrefix(q.URL.Path, "/line/") {
			c.line.ServeHTTP(w, q)
			return
		}
		c.Lock()
		defer c.Unlock()
		var in struct {
			Code   string
			Sealed []byte
			Repos  []string
			Me     string
			Why    check.Rest
			On     bool
		}
		_ = json.NewDecoder(q.Body).Decode(&in)
		var out any = "ok"
		switch {
		case strings.HasPrefix(q.URL.Path, "/boat/"):
			if out = map[string]any{"commands": append([]ran{}, c.ran...)}; q.Header.Get("Authorization") != "Bearer reads" || q.URL.Path != "/boat/sandboxes/box/command-history" {
				t.Errorf("Boat was asked for %s", q.URL.Path)
			}
			if c.boat > 0 {
				w.WriteHeader(c.boat)
			}
		case q.URL.Path == "/api/trade" && in.Code == "K7QM-2XRD":
			out = map[string]string{"session": "secret"}
		case q.URL.Path == "/api/trade":
			w.WriteHeader(http.StatusBadRequest)
			out = map[string]string{"error": "this code is too old"}
		case q.Header.Get("Authorization") != "Bearer secret":
			w.WriteHeader(http.StatusUnauthorized)
		case q.URL.Path == "/api/cloud/link" && len(in.Repos) == 0: // Someone signs in, before any project.
			c.me, out = in.Me, []string{}
		case q.URL.Path == "/api/cloud/link" && !c.line.knows(in.Me):
			w.WriteHeader(http.StatusBadRequest)
			out = map[string]string{"error": "Update herdctrl on your computer first."}
		case q.URL.Path == "/api/cloud/link" && len(in.Repos) == 0: // It only shows its key.
		case q.URL.Path == "/api/cloud/machine" && c.empty:
			out = watch.Key{}
		case q.URL.Path == "/api/cloud/machine":
			out = c.box
		case q.URL.Path == "/api/cloud/key" && c.empty:
			out = map[string][]byte{"key": nil}
		case q.URL.Path == "/api/cloud/link" && c.empty:
			if len(in.Sealed) > 0 {
				t.Error("something secret went to a cloud without a machine")
			}
			c.me, out = in.Me, []map[string]string{{"Repo": in.Repos[0]}}
		case q.URL.Path == "/api/cloud/key":
			at := c.key.PublicKey().Bytes()
			out = map[string]any{"key": at, "account": c.account, "signature": ed25519.Sign(c.signer, fmt.Appendf(nil, "herdctrl cloud machine\n%d\n%s", c.account, at))}
		case q.URL.Path == "/api/cloud/link":
			text, err := hpke.Open(c.key, hpke.HKDFSHA256(), hpke.ChaCha20Poly1305(), []byte("herdctrl-cloud identity"), in.Sealed)
			if err != nil {
				t.Error(err)
			}
			c.has = nil
			_ = json.Unmarshal(text, &c.has)
			c.repos, c.me = in.Repos, in.Me
			out = []map[string]string{{"Repo": in.Repos[0], "Problem": c.problem}}
		case strings.HasPrefix(q.URL.Path, "/api/agents/"):
			plan, do, _ := strings.Cut(strings.TrimPrefix(q.URL.Path, "/api/agents/"), "/")
			c.line.set(func() {
				i := slices.IndexFunc(c.line.plans, func(p CloudPlan) bool { return p.Agent == plan })
				switch do {
				case "rest", "go-on":
					c.line.plans = slices.Clone(c.line.plans)
					c.line.plans[i].Rests = in.Why // or nothing
				case "busy":
					c.busy = append(c.busy, in.On)
					out = map[string]bool{"Here": c.line.plans[i].Busy}
				}
			})
		case q.URL.Path == "/api/cloud/unlink":
			c.has = nil
		case q.URL.Path == "/api/me":
			out = map[string]any{}
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	c.line.URL = c.URL // which is in the proof
	t.Cleanup(c.Close)
	return c
}

func (c *cloud) file(name string) string {
	c.Lock()
	defer c.Unlock()
	return string(c.has[name])
}

// view only reads what the page shows, so that the app's own looks do the work.
func (r *running) view() (v View) {
	r.p.t.Helper()
	q, _ := http.NewRequest("GET", r.url+"/view", nil)
	q.Header.Set("X-Herdctrl-Key", r.key)
	res, err := http.DefaultClient.Do(q)
	if err != nil {
		r.p.t.Fatal(err)
	}
	defer res.Body.Close()
	if err := json.NewDecoder(res.Body).Decode(&v); err != nil {
		r.p.t.Fatal(err)
	}
	return v
}

func (r *running) until(what string, ok func(CloudView) bool) {
	r.p.t.Helper()
	var v View
	for end := time.Now().Add(patience); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		if v = r.view(); v.Cloud != nil && ok(*v.Cloud) {
			return
		}
	}
	r.p.t.Fatalf("never %s: %+v", what, v.Cloud)
}

func TestLinkTheCloud(t *testing.T) {
	t.Parallel()
	c, ana := newCloud(t), people(t, "ana", "jan")[0]
	c.line.plans = []CloudPlan{{Agent: "claude", Plan: "Max", Personal: true, SignedIn: true}, {Agent: "claude2", Plan: "Team", Company: "acme", SignedIn: true}}
	ana.env = append(ana.env, c.env()...)
	r := ana.app()
	r.do(order{Do: "add project", Path: ana.checkout})
	if _, problem := r.ask(order{Do: "link cloud", Note: "wrong"}); problem != "this code is too old" {
		t.Error(problem)
	}
	r.do(order{Do: "link cloud", Note: " K7QM-2XRD "})
	r.until("ready", func(v CloudView) bool {
		v.Ran = nil
		return reflect.DeepEqual(v, CloudView{Linked: true, Ready: true, Dashboard: c.URL + "/app", Plans: c.line.plans, Helping: []string{"jan"}})
	})
	if key := ana.key(); key == "" || !strings.Contains(c.file("people.json"), "jan") || c.repos[0] != "acme/app" {
		t.Errorf("the machine has %v of %v", c.has, c.repos)
	}

	// A plan that I unlink on the site goes from Settings at once. The app looks by itself only once a minute.
	c.line.set(func() { c.line.plans = c.line.plans[:1] })
	r.until("one plan", func(v CloudView) bool { return len(v.Plans) == 1 && v.Plans[0].Agent == "claude" })

	// A new name goes there by itself.
	s := r.do(order{Do: "look"}).Settings
	s.Name = "anna"
	r.do(order{Do: "settings", Settings: &s})
	r.until("renamed", func(CloudView) bool { return strings.Contains(c.file("settings.json"), "anna") })

	// The cloud says what is wrong, and trying again finds it fixed.
	c.Lock()
	c.problem = "herdctrl's GitHub app is not on it"
	c.Unlock()
	r.do(order{Do: "retry cloud"})
	r.until("a problem", func(v CloudView) bool { return v.Linked && v.Problem == "acme/app: herdctrl's GitHub app is not on it" })
	c.Lock()
	c.problem = ""
	c.Unlock()
	r.do(order{Do: "retry cloud"})
	r.until("fixed", func(v CloudView) bool { return v.Linked && v.Ready && v.Problem == "" })

	if v := r.do(order{Do: "unlink cloud"}); !reflect.DeepEqual(*v.Cloud, CloudView{}) || c.file("key") != "" || exists(filepath.Join(ana.dir, "herdctrl", "cloud.json")) {
		t.Errorf("still linked: %+v", v.Cloud)
	}
}

// Someone who only sends needs no machine. When they link their first plan, or their machine is lost, it gets everything
// without them.
func TestANewMachineGetsEverything(t *testing.T) {
	t.Parallel()
	c, ana := newCloud(t), people(t, "ana", "jan")[0]
	c.empty = true
	ana.env = append(ana.env, c.env()...)
	r := ana.app()
	r.do(order{Do: "add project", Path: ana.checkout})
	r.do(order{Do: "link cloud", Note: "K7QM-2XRD"})
	key := ana.key()
	r.until("linked without a machine", func(v CloudView) bool {
		c.Lock()
		defer c.Unlock()
		return v.Ready && v.Linked && c.me == key && c.has == nil
	})
	c.Lock()
	c.empty = false
	c.Unlock()
	c.line.set(func() { c.line.relink = key })
	r.do(order{Do: "look"})
	r.until("sent again", func(CloudView) bool { return c.file("key") != "" })
}

// Whoever breaks into the site can answer with a key of their own, or with a real machine that is theirs.
func TestMyKeyGoesOnlyToMyMachine(t *testing.T) {
	t.Parallel()
	for name, try := range map[string]struct {
		gh      string // who is signed in on this computer
		says    string
		breakIn func(*cloud)
	}{
		"not signed by the keeper": {"", "could not show that the cloud machine is yours", func(c *cloud) { _, c.signer, _ = ed25519.GenerateKey(nil) }},
		"the machine of another":   {"ana", "another GitHub account than ana", func(c *cloud) { c.account = 8 }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, ana := newCloud(t), people(t, "ana", "jan")[0]
			ana.env = append(append(ana.env, c.env()...), "GH_ME="+try.gh)
			try.breakIn(c)
			r := ana.app()
			r.do(order{Do: "add project", Path: ana.checkout})
			r.do(order{Do: "link cloud", Note: "K7QM-2XRD"})
			r.until("a warning", func(v CloudView) bool { return !v.Ready && strings.Contains(v.Problem, try.says) })
			if c.file("key") != "" {
				t.Error("the key went there")
			}
		})
	}
}

// Whoever broke into the site can say that I am them, and then give their own machine, which is signed. gh knows better.
func TestTheSiteCannotSayThatIAmSomeoneElse(t *testing.T) {
	t.Parallel()
	c, ana := newCloud(t), people(t, "ana", "jan")[0]
	ana.env = append(append(ana.env, c.env()...), "GH_ME=ana")
	key := ana.loaded().key
	c.line.set(func() { c.line.shows(key, "eve") })
	c.account = c.line.accounts[key].ID
	r := ana.app()
	r.do(order{Do: "add project", Path: ana.checkout})
	_, state, _ := strings.Cut(r.do(order{Do: "sign in"}).SigningIn.URL, "&state=")
	res, err := http.Get(r.url + "/signed?code=K7QM-2XRD&state=" + state)
	if err != nil || res.StatusCode != 200 {
		t.Fatal(res, err)
	}
	res.Body.Close()
	r.until("a warning", func(v CloudView) bool {
		return c.file("key") != "" || strings.Contains(v.Problem, "another GitHub account than ana")
	})
	if c.file("key") != "" {
		t.Error("the key went to the machine of eve")
	}
}

// Without gh, the first machine that is signed counts, and none of another person after it.
func TestTheMachineStaysTheSamePersons(t *testing.T) {
	t.Parallel()
	c, ana := newCloud(t), people(t, "ana", "jan")[0]
	ana.env = append(append(ana.env, c.env()...), "GH_ME=")
	r := ana.app()
	r.do(order{Do: "add project", Path: ana.checkout})
	r.do(order{Do: "link cloud", Note: "K7QM-2XRD"})
	r.until("ready", func(v CloudView) bool { return v.Ready })
	c.Lock()
	c.account, c.has = 8, nil
	c.Unlock()
	r.do(order{Do: "retry cloud"})
	r.until("a warning", func(v CloudView) bool { return strings.Contains(v.Problem, "the cloud machine of another person") })
	if c.file("key") != "" {
		t.Error("the key went there")
	}
}

// Whoever controls the whole server can sign a machine of their own. My key opens my tasks, so it waits for my yes.
func TestAnotherMachineNeedsAYes(t *testing.T) {
	t.Parallel()
	c, ana := newCloud(t), people(t, "ana", "jan")[0]
	ana.env = append(ana.env, c.env()...)
	r := ana.app()
	r.do(order{Do: "add project", Path: ana.checkout})
	r.do(order{Do: "link cloud", Note: "K7QM-2XRD"})
	r.until("ready", func(v CloudView) bool { return v.Ready })

	swap := func() {
		t.Helper()
		key, err := hpke.MLKEM768X25519().GenerateKey()
		if err != nil {
			t.Fatal(err)
		}
		c.Lock()
		c.key, c.has = key, nil
		c.Unlock()
	}
	waits := func(when string) {
		t.Helper()
		r.until("a question "+when, func(v CloudView) bool {
			return v.New && !v.Ready && strings.Contains(v.Problem, "your cloud machine is a new one")
		})
		if c.file("key") != "" {
			t.Errorf("%s: the key went there without a yes", when)
		}
	}
	swap()
	r.do(order{Do: "retry cloud"}) // which is no yes
	waits("after another try")
	if v := r.do(order{Do: "look"}); !slices.ContainsFunc(v.Alerts, func(a Alert) bool { return a.ID == "machine-new" }) {
		t.Errorf("nobody is told: %+v", v.Alerts)
	}

	// Cutting the link and asking for a new one gives the server no second first time.
	c.line.set(func() { delete(c.line.computers, "secret") })
	r.until("a lost link", func(v CloudView) bool { return !v.Linked })
	c.line.set(func() { c.line.computers["secret"] = &computer{} })
	r.do(order{Do: "link cloud", Note: "K7QM-2XRD"})
	waits("after a new link")

	// A yes is for the machine that they were asked about, and not for the next one.
	swap()
	r.do(order{Do: "trust cloud"})
	waits("about the next machine")
	r.do(order{Do: "trust cloud"})
	r.until("ready after a yes", func(v CloudView) bool { return v.Ready && !v.New && v.Problem == "" })
	if key := ana.key(); key == "" || c.file("key") == "" {
		t.Error("the machine did not get the key after the yes")
	}
}

func TestWhatRanOnMyMachine(t *testing.T) {
	t.Parallel()
	c, ana := newCloud(t), people(t, "ana", "jan")[0]
	c.empty = true
	ana.env = append(ana.env, c.env()...)
	r := ana.app()
	r.do(order{Do: "add project", Path: ana.checkout})
	r.do(order{Do: "link cloud", Note: "K7QM-2XRD"})
	r.until("linked", func(v CloudView) bool { return v.Linked && v.Ready })
	if v := r.view().Cloud; v.Ran != nil {
		t.Errorf("a machine that is not there has a list: %+v", v.Ran)
	}

	a, now := ana.loaded(), time.Now()
	again := func(change func(*watch.Seen)) { // as if the time for the next look came
		t.Helper()
		looking := "machine.json"
		var seen watch.Seen
		if err := a.read(looking, &seen); err != nil {
			t.Fatal(err)
		}
		seen.Tried = time.Time{}
		change(&seen)
		if err := a.write(looking, seen); err != nil {
			t.Fatal(err)
		}
		r.do(order{Do: "look"})
	}
	same := func(*watch.Seen) {}
	// A look that was still under way writes over what again wrote, so it comes again until the app says it.
	says := func(change func(*watch.Seen), what string, ok func(watch.Report) bool) {
		t.Helper()
		var last time.Time
		r.until(what, func(v CloudView) bool {
			if v.Ran != nil && ok(*v.Ran) {
				return true
			}
			if time.Since(last) > 5*time.Second {
				again(change)
				last = time.Now()
			}
			return false
		})
	}

	// The machine is there before its key is.
	c.Lock()
	c.empty, c.box.Key = false, ""
	c.Unlock()
	r.do(order{Do: "retry cloud"})
	r.until("ready", func(v CloudView) bool { return v.Ready && c.file("key") != "" })
	says(same, "no key yet", func(v watch.Report) bool { return strings.Contains(v.First, "is not made yet") && !v.Bad })

	c.Lock()
	c.box.Key = "reads"
	c.ran = []ran{{"/opt/herdctrl/bin/herdctrl-worker serve", "process", now.Add(-time.Hour)}}
	c.Unlock()
	says(same, "only herdctrl", func(v watch.Report) bool {
		return strings.HasPrefix(v.First, "Only herdctrl ran commands") && len(v.Lines) == 1 && len(v.Notes) == 0
	})

	c.Lock()
	c.boat = http.StatusBadGateway
	c.Unlock()
	says(same, "no list", func(v watch.Report) bool { return strings.Contains(v.First, "cannot be read") })

	// Then it was off for two days, and somebody was there meanwhile. The site cuts the link, so that nobody sees it.
	c.Lock()
	c.boat, c.ran = 0, append(c.ran, ran{"cat ~/.claude/.credentials.json", "exec", now.Add(-time.Minute)})
	c.Unlock()
	c.line.set(func() { delete(c.line.computers, "secret") })
	r.until("a lost link", func(v CloudView) bool { return !v.Linked })
	says(func(s *watch.Seen) { s.Last = now.Add(-48 * time.Hour) }, "the strange line and the gap", func(v watch.Report) bool {
		return v.Bad && v.Lines[0].Command == "cat ~/.claude/.credentials.json" && strings.Contains(strings.Join(v.Notes, " "), "Nobody looked from")
	})
	if v := r.do(order{Do: "look"}); !slices.ContainsFunc(v.Alerts, func(a Alert) bool { return strings.HasPrefix(a.Title, "Something strange ran") }) {
		t.Errorf("nobody is told: %+v", v.Alerts)
	}
}

func TestAListThatIsTooLongIsNoAllClear(t *testing.T) {
	for _, lines := range [][]watch.Line{nil, {{Did: "Another program ran on the machine"}}} {
		v := View{Cloud: &CloudView{Ran: &watch.Report{Bad: true, Lines: lines}}}
		v.alert(time.Now())
		if len(v.Alerts) != 1 || !strings.HasPrefix(v.Alerts[0].Title, "Too much ran") {
			t.Errorf("%+v", v.Alerts)
		}
	}
}

func TestACloudHasASigner(t *testing.T) {
	if (cloudAddress == "") != (cloudSigner == "") {
		t.Error("cloudAddress and cloudSigner go together. Without the signer nobody can link")
	}
}

func TestNoCloudWithoutAnAddress(t *testing.T) {
	t.Parallel()
	r := people(t, "ana", "jan")[0].app()
	if v := r.do(order{Do: "look"}); v.Cloud != nil {
		t.Errorf("the app mentions a cloud: %+v", v.Cloud)
	}
	if _, problem := r.ask(order{Do: "link cloud", Note: "K7QM-2XRD"}); problem != "this herdctrl has no website to link with" {
		t.Error(problem)
	}
}

func TestUninstallUnlinksTheCloud(t *testing.T) {
	t.Parallel()
	c, ana := newCloud(t), people(t, "ana", "jan")[0]
	ana.env = append(ana.env, c.env()...)
	r := ana.app()
	r.do(order{Do: "add project", Path: ana.checkout})
	r.do(order{Do: "link cloud", Note: "K7QM-2XRD"})
	r.until("ready", func(v CloudView) bool { return v.Ready })
	r.stop()
	says(t, ana.herdctrl("uninstall", "--yes"), "is gone")
	if c.file("key") != "" {
		t.Error("the key is still on the machine")
	}
}

// People leads to what I have on the site alone: my groups there and the open source projects that I look after or give to.
func TestSpacesOfTheSite(t *testing.T) {
	var me siteSpaces
	if err := json.Unmarshal([]byte(`{"Pools": [
		{"Kind": "friends", "Name": "Studio", "State": "in", "Count": 4}, {"Kind": "friends", "Name": "Mine", "Mine": true, "Count": 1},
		{"Kind": "friends", "Name": "ben", "Pair": true, "State": "in"}, {"Kind": "friends", "Name": "Asked", "State": "asked"}, {"Kind": "company", "Name": "acme", "State": "in"},
		{"Kind": "oss", "Repo": "Flock/Wool", "Pledges": [{"Percent": 10}]}, {"Kind": "oss", "Repo": "flock/hay", "Pledges": [{}]}, {"Kind": "oss", "Repo": "flock/none", "Pledges": []}],
		"Projects": [{"Repo": "flock/wool", "Mine": true}, {"Repo": "flock/bell", "State": "in"}, {"Repo": "flock/asked", "State": "asked"}]}`), &me); err != nil {
		t.Fatal(err)
	}
	want := []Space{{Group: "Studio", People: 4}, {Group: "Mine", People: 1, Mine: true}, {Repo: "flock/wool", Mine: true, Gives: true}, {Repo: "flock/bell"}, {Repo: "flock/hay", Gives: true}}
	if got := me.spaces(); !slices.Equal(got, want) {
		t.Errorf("%+v", got)
	}
}
