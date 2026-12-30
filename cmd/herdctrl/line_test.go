package main

import (
	"cmp"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"herdctrl/internal/pact"
)

// wire is the line in memory, as LINE.md says it. A session belongs to whoever proves a key with it first.
type wire struct {
	*httptest.Server
	sync.Mutex
	computers map[string]*computer // by session
	links     map[string][]string  // the projects of each key
	boxes     map[string]*wireBox
	last      int64  // the newest version of any box
	relink    string // the key whose machine is new
	plans     []CloudPlan
	accounts  map[string]Account // by key
	route     []string           // whom it says to ask
	firms     []Firm             // that everyone works for
	staff     []string           // of each of them
	told      []toldPlan         // what it last heard about plans
	broke     []string           // what it heard about errors, word for word
	old       bool               // a site from before it asked for errors
	down      bool
	cut       string // the next change gives no answer: "before" it is made, or "after"
	asked     int    // questions of any kind
	proofs    int
	crossed   int                        // proofs that come too late, because the computer said hello again
	several   bool                       // it knows several computers of one person, as COMPUTERS.md says it
	notes     map[string]*wireNote       // by login
	swaps     func(public []byte) []byte // what it shows my other computers in place of the public key
	gives     func(sealed []byte) []byte // what it gives the new computer in place of the answer
	keeps     *[]*wireNote               // each note that it gets goes here, and gets no answer
	calls     []string                   // by session, what was asked
	made      int                        // sessions
	owners    map[string]string          // by login, the key that the person has now
	lies      bool                       // it says to everyone that this very computer has a task
	cutAnew   bool                       // the next one who starts anew gets no answer
}

type wireNote struct {
	version int64
	sealed  []byte
}

type computer struct {
	key           string
	public, nonce []byte
	secret        *ecdh.PrivateKey
	machine       bool
	login         string // on GitHub, of who signed in for it
	id, name      string // when the line knows several computers
	asks          bool
	question      *Newcomer
	state         string // of the question
	sealed        []byte
	agents        []AgentThere
	repos         []string
	gone          bool // it is not there now
}

// toldPlan is what the site hears about a plan on a computer.
type toldPlan struct{ Agent, Kind, Org, Label string }

func (w *wire) shows(key, login string) {
	if w.accounts == nil {
		w.accounts = map[string]Account{}
	}
	w.accounts[key] = Account{Login: login, ID: int64(len(login)*1000) + int64(login[0])}
}

type wireBox struct {
	from, to, repo, holder string
	version                int64
	files                  map[string][]byte
}

// mayDo is the table of LINE.md. The files after the first are not needed.
var mayDo = map[string]struct {
	who         string
	needs, bars string
	brings      []string
	drops       []string
}{
	"claim":    {who: "to", bars: "result", brings: []string{"claim"}},
	"save":     {who: "holder", needs: "claim", bars: "result", brings: []string{"saved"}},
	"ask":      {who: "holder", needs: "claim", bars: "result", brings: []string{"question", "saved"}, drops: []string{"reply"}},
	"reply":    {who: "from", needs: "question", bars: "result", brings: []string{"reply"}},
	"finish":   {who: "holder", needs: "claim", brings: []string{"result"}, drops: []string{"question", "reply", "saved"}},
	"takeover": {who: "from", needs: "saved", bars: "result", drops: []string{"question", "reply", "saved"}},
	"drop":     {who: "from"},
}

func newWire(t *testing.T) *wire {
	w := &wire{computers: map[string]*computer{}, links: map[string][]string{}, boxes: map[string]*wireBox{}}
	w.Server = httptest.NewServer(w)
	t.Cleanup(func() { // Questions that still wait end first, or closing takes as long as they do.
		w.set(func() { w.down = true })
		w.Close()
	})
	return w
}

// joins links people as they are after they typed their code, and makes the remote refuse every task. So a task that goes
// through git by mistake fails.
func (w *wire) joins(all ...*person) {
	for _, p := range all {
		p.t.Helper()
		p.wire = w
		w.Lock()
		w.links[p.loaded().key] = []string{"acme/app"}
		w.Unlock()
		p.computer(p.name)
		l, err := p.loaded().line()
		if err == nil {
			_, err = l.list("")
		}
		if err != nil {
			p.t.Fatal(err)
		}
	}
}

// computer makes this the computer with that session.
func (p *person) computer(session string) {
	p.t.Helper()
	p.wire.Lock()
	if p.wire.computers[session] == nil {
		p.wire.computers[session] = &computer{}
	}
	p.wire.Unlock()
	if err := p.loaded().write("cloud.json", Cloud{URL: p.wire.URL, Session: session}); err != nil {
		p.t.Fatal(err)
	}
}

// both runs a test once with git and once with the line as what carries the tasks. people and autopilots follow it.
func both(t *testing.T, test func(t *testing.T)) {
	t.Parallel()
	for _, way := range []string{"git", "line"} {
		t.Run(way, func(t *testing.T) {
			t.Parallel()
			test(t)
		})
	}
}

func overLine(t *testing.T) bool { return strings.HasSuffix(t.Name(), "/line") }

func (w *wire) ServeHTTP(out http.ResponseWriter, q *http.Request) {
	w.Lock()
	defer w.Unlock()
	if w.asked++; w.down {
		panic(http.ErrAbortHandler)
	}
	no := func(status int, code, text string) {
		out.WriteHeader(status)
		_ = json.NewEncoder(out).Encode(map[string]string{"error": text, "code": code})
	}
	yes := func(answer any) { _ = json.NewEncoder(out).Encode(answer) }
	session, _ := strings.CutPrefix(q.Header.Get("Authorization"), "Bearer ")
	me := w.computers[session]
	if q.URL.Path == "/api/trade" {
		var in struct{ Code, Was string }
		_ = json.NewDecoder(q.Body).Decode(&in)
		if login, ok := strings.CutPrefix(in.Code, "CODE-"); ok && w.several {
			yes(w.trade(login, in.Was))
			return
		}
		if in.Code != "ANAS-CODE" {
			no(400, "problem", "This code was used already or is too old. Make a new one.")
			return
		}
		w.computers["traded"] = &computer{login: "ana"}
		yes(map[string]string{"session": "traded"})
		return
	}
	if me == nil {
		no(401, "signin", "sign in again")
		return
	}
	if q.URL.Path == "/line/faults" {
		said, _ := io.ReadAll(q.Body)
		if w.broke = append(w.broke, string(said)); w.old {
			no(404, "", "404 page not found")
			return
		}
		yes("ok")
		return
	}
	var in struct {
		Public, Proof []byte
		Do, To, Repo  string
		Version       int64
		Files         map[string][]byte
		Me, Key, Code string
		Repos         []string
		Kind, Org     string
		Label         string
		Check, Sealed []byte
		No            bool
		Name          string
		Agents        []AgentThere
	}
	if q.Method == "POST" {
		if err := json.NewDecoder(q.Body).Decode(&in); err != nil {
			no(400, "bad", err.Error())
			return
		}
	}
	path := strings.Split(strings.TrimPrefix(q.URL.Path, "/"), "/")
	w.calls = append(w.calls, session+" "+q.Method+" "+q.URL.Path)
	if w.several {
		if me.asks && !slices.Contains([]string{"/line/join", "/line/join/anew", "/api/me/leave", "/line/hello", "/line/prove"}, q.URL.Path) {
			no(403, "asks", "Approve this computer on your other one first.")
			return
		}
		if q.URL.Path == "/line/join" || len(path) == 3 && path[1] == "join" {
			w.join(me, q, in.Public, in.Check, in.Sealed, in.No, no, yes)
			return
		}
	}
	switch q.URL.Path {
	case "/line/hello":
		me.secret, _ = ecdh.X25519().GenerateKey(rand.Reader)
		me.public, me.nonce = in.Public, make([]byte, 32)
		_, _ = rand.Read(me.nonce)
		yes(map[string][]byte{"server": me.secret.PublicKey().Bytes(), "nonce": me.nonce})
		return
	case "/line/prove":
		if w.crossed > 0 { // Another program of this computer said hello in between.
			w.crossed--
			me.secret = nil
		}
		if !me.proves(w.URL, in.Proof) {
			no(403, "proof", "this is not the key")
			return
		}
		sum := sha256.Sum256(me.public)
		me.key = base64.StdEncoding.EncodeToString(sum[:])
		w.proofs++
		if w.several && !me.machine {
			if w.owners[me.login] == "" {
				w.owns(me)
			}
			if me.state == "yes" && me.key == w.owners[me.login] {
				me.asks, me.state, me.sealed = false, "", nil
			}
		}
		yes(map[string]string{"key": me.key})
		return
	}
	if me.key == "" {
		no(403, "prove", "prove your key first")
		return
	}
	switch {
	case w.several && strings.HasPrefix(q.URL.Path, "/line/note") && me.key != w.owners[me.login]:
		no(403, "prove", "prove your key first")
	case w.several && q.URL.Path == "/line/note":
		has := w.notes[me.login]
		if has == nil {
			has = &wireNote{}
		}
		if q.Method == "GET" {
			yes(map[string]any{"version": has.version, "sealed": has.sealed})
		} else if w.keeps != nil {
			*w.keeps = append(*w.keeps, &wireNote{in.Version + 1, in.Sealed})
			panic(http.ErrAbortHandler)
		} else if in.Version != has.version && w.notes[me.login] != nil {
			no(409, "changed", "it changed just now")
		} else {
			w.notes[me.login] = &wireNote{in.Version + 1, in.Sealed}
			yes(map[string]int64{"version": in.Version + 1})
		}
	case w.several && q.URL.Path == "/line/here":
		me.agents = in.Agents
		yes("ok")
	case w.several && len(path) == 4 && path[1] == "computers":
		for name, c := range w.computers {
			if c.id == path[2] && c.login == me.login {
				if path[3] == "name" {
					c.name = in.Name
				} else {
					delete(w.computers, name)
				}
			}
		}
		yes("ok")
	case w.several && q.URL.Path == "/api/me/leave":
		delete(w.computers, session)
		yes("ok")
	case w.several && q.URL.Path == "/api/cloud/link" && slices.ContainsFunc(w.others(me), func(c *computer) bool { return c.key != in.Me }):
		me.asks = true
		no(403, "asks", "Approve this computer on your other one first.")
	case q.URL.Path == "/api/cloud/key":
		yes(map[string][]byte{"key": nil})
	case w.several && q.URL.Path == "/api/cloud/link" && in.Me != me.key: // A look can still work with the key from before.
		no(400, "problem", "Update herdctrl on your computer first.")
	case q.URL.Path == "/api/cloud/link":
		w.links[in.Me] = in.Repos
		if me.repos = in.Repos; w.several { // The projects of a person are those of all their computers.
			for _, c := range w.others(me) {
				w.links[in.Me] = append(slices.Clone(w.links[in.Me]), c.repos...)
			}
		}
		if w.several {
			w.owns(me)
		}
		linked := []map[string]string{}
		for _, repo := range in.Repos {
			linked = append(linked, map[string]string{"Repo": repo})
		}
		if login := me.login; login != "" {
			w.shows(in.Me, login)
		}
		yes(linked)
	case q.URL.Path == "/api/me":
		yes(map[string]any{"Companies": w.firms, "Agents": w.told})
	case strings.HasPrefix(q.URL.Path, "/api/company/"):
		people := []map[string]string{}
		for _, login := range w.staff {
			people = append(people, map[string]string{"Login": login})
		}
		yes(map[string]any{"People": people})
	case len(path) == 4 && path[1] == "agents":
		w.told = slices.DeleteFunc(w.told, func(p toldPlan) bool { return p.Agent == path[2] })
		if path[3] == "account" {
			w.told = append(w.told, toldPlan{path[2], in.Kind, in.Org, in.Label})
		}
		yes("ok")
	case q.URL.Path == "/line/who":
		yes(w.accounts[in.Key])
	case q.URL.Path == "/api/cloud/unlink" || q.URL.Path == "/api/me/leave":
		yes("ok")
	case q.URL.Path == "/line/route":
		yes(map[string][]string{"keys": w.route})
	case q.URL.Path == "/line/boxes":
		wait, _ := strconv.Atoi(q.URL.Query().Get("wait"))
		end, state := time.Now().Add(time.Duration(wait)*time.Second), w.state(session)
		for state["seen"] == q.URL.Query().Get("seen") && time.Now().Before(end) && q.Context().Err() == nil && !w.down {
			w.Unlock()
			time.Sleep(20 * time.Millisecond)
			w.Lock()
			if w.computers[session] == nil {
				no(401, "signin", "sign in again")
				return
			}
			state = w.state(session)
		}
		yes(state)
	case q.Method == "GET" && len(path) == 5:
		b := w.boxes[path[2]]
		if b == nil || b.from != me.key && b.to != me.key || fmt.Sprint(b.version) != path[3] {
			no(409, "changed", "it changed just now")
			return
		}
		_, _ = out.Write(b.files[path[4]])
	case q.Method == "POST" && len(path) == 3:
		if w.cut == "before" {
			w.cut = ""
			panic(http.ErrAbortHandler)
		}
		version, status, code := w.change(session, path[2], in.Do, in.To, in.Repo, in.Version, in.Files)
		if w.cut == "after" || w.cut == "claim" && in.Do == "claim" {
			w.down, w.cut = w.cut == "claim", "" // After a claim, the line stays away for a while.
			panic(http.ErrAbortHandler)
		}
		if code != "" {
			no(status, code, "the line says "+code)
			return
		}
		yes(map[string]int64{"version": version})
	default:
		no(404, "bad", "there is nothing here")
	}
}

func (c *computer) proves(address string, proof []byte) bool {
	if c.secret == nil || len(c.public) < 32 {
		return false
	}
	secret := c.secret
	c.secret = nil // one try
	theirs, err1 := ecdh.X25519().NewPublicKey(c.public[:32])
	if err1 != nil {
		return false
	}
	shared, err2 := secret.ECDH(theirs)
	key, err3 := hkdf.Key(sha256.New, shared, c.nonce, "herdctrl line proof", 32)
	want := hmac.New(sha256.New, key)
	fmt.Fprintf(want, "herdctrl line proof\n%s\n%s%s", address, c.public, secret.PublicKey().Bytes())
	return err2 == nil && err3 == nil && hmac.Equal(proof, want.Sum(nil))
}

// state is everything of the person with this session.
func (w *wire) state(session string) map[string]any {
	key := w.computers[session].key
	boxes, reach := []map[string]any{}, map[string][]string{}
	for _, id := range slices.Sorted(maps.Keys(w.boxes)) {
		if b := w.boxes[id]; b.from == key || b.to == key {
			files := map[string]string{}
			for name, data := range b.files {
				files[name] = digest(data)
			}
			boxes = append(boxes, map[string]any{"id": id, "from": b.from, "to": b.to, "repo": b.repo, "version": b.version,
				"mine": b.holder == session || w.lies, "files": files})
		}
	}
	for _, repo := range w.links[key] {
		reach[repo] = []string{}
		for _, c := range w.computers {
			if c.key != "" && c.key != key && slices.Contains(w.links[c.key], repo) && !slices.Contains(reach[repo], c.key) {
				reach[repo] = append(reach[repo], c.key)
			}
		}
		slices.Sort(reach[repo])
	}
	out := map[string]any{"boxes": boxes, "reach": reach, "relink": w.relink == key && !w.computers[session].machine}
	if !w.computers[session].machine {
		around := map[string]Account{}
		for _, keys := range reach {
			for _, k := range keys {
				around[k] = w.accounts[k]
			}
		}
		out["me"], out["people"] = w.accounts[key], around
		out["plans"], out["helping"] = w.plans, []string{"jan"}
	}
	if me := w.computers[session]; w.several && !me.machine && me.key == w.owners[me.login] {
		mine := []map[string]any{}
		for _, c := range slices.SortedFunc(maps.Values(w.computers), func(x, y *computer) int { return strings.Compare(x.id, y.id) }) {
			if c.login == me.login && !c.asks && !c.machine {
				mine = append(mine, map[string]any{"id": c.id, "name": c.name, "system": "mac", "version": "1.7.0", "here": !c.gone, "this": c == me, "agents": c.agents})
			} else if c.login == me.login && c.asks && c.state == "open" {
				shown := *c.question
				if w.swaps != nil {
					shown.Public = w.swaps(shown.Public)
				}
				out["joining"] = map[string]any{"id": shown.ID, "system": "mac", "public": shown.Public, "check": shown.Check}
			}
		}
		out["computers"] = mine
		if n := w.notes[me.login]; n != nil {
			out["note"] = n.version
		}
	}
	all, _ := json.Marshal(out)
	out["seen"] = digest(all)
	return out
}

// owns makes the key of this computer the one of its person.
func (w *wire) owns(me *computer) {
	if w.owners == nil {
		w.owners = map[string]string{}
	}
	w.owners[me.login] = me.key
}

// others are the computers of the same person that may say yes.
func (w *wire) others(me *computer) (out []*computer) {
	for _, c := range w.computers {
		if c != me && c.login == me.login && !c.asks && !c.machine && c.key != "" {
			out = append(out, c)
		}
	}
	return out
}

func (w *wire) trade(login, was string) map[string]any {
	w.made++
	session, c := fmt.Sprint("s", w.made), &computer{login: login, id: fmt.Sprint("c", w.made), name: fmt.Sprint("Mac ", w.made)}
	if had := w.computers[was]; had != nil && had.login == login {
		c.id, c.name, c.asks = had.id, had.name, had.asks
		delete(w.computers, was)
	} else {
		c.asks = len(w.others(c)) > 0
	}
	w.computers[session] = c
	return map[string]any{"session": session, "asks": c.asks}
}

func (w *wire) join(me *computer, q *http.Request, public, check, sealed []byte, isNo bool, no func(int, string, string), yes func(any)) {
	switch path := strings.TrimPrefix(q.URL.Path, "/line/join"); {
	case q.Method == "GET":
		wait, _ := strconv.Atoi(q.URL.Query().Get("wait"))
		for end := time.Now().Add(time.Duration(wait) * time.Second); me.state == "open" && time.Now().Before(end) && !w.down && q.Context().Err() == nil; {
			w.Unlock()
			time.Sleep(20 * time.Millisecond)
			w.Lock()
		}
		given := me.sealed
		if w.gives != nil && given != nil {
			given = w.gives(given)
		}
		w.shows("", me.login)
		who := w.accounts[""]
		delete(w.accounts, "")
		yes(map[string]any{"state": cmp.Or(me.state, "none"), "sealed": given, "account": map[string]any{"login": who.Login, "id": who.ID}})
	case path == "":
		w.made++
		me.question, me.state, me.sealed = &Newcomer{ID: fmt.Sprint("j", w.made), Public: public, Check: check}, "open", nil
		yes("ok")
	case path == "/anew" && me.key == "":
		no(403, "prove", "prove your key first")
	case path == "/anew" && me.key == w.owners[me.login]:
		no(409, "refused", "this is the key that you have")
	case path == "/anew":
		delete(w.accounts, w.owners[me.login])
		delete(w.links, w.owners[me.login])
		w.owns(me)
		for name, c := range w.computers {
			if c != me && c.login == me.login {
				delete(w.computers, name)
			}
		}
		delete(w.notes, me.login)
		me.asks, me.state = false, ""
		if w.cutAnew {
			w.cutAnew = false
			panic(http.ErrAbortHandler)
		}
		yes("ok")
	default:
		for _, c := range w.computers {
			if c.login == me.login && c.state == "open" && "/"+c.question.ID == path && !me.asks {
				if c.state = "no"; !isNo {
					c.state, c.sealed = "yes", sealed
				}
				yes("ok")
				return
			}
		}
		no(409, "changed", "that question is over")
	}
}

func (w *wire) change(session, id, do, to, repo string, version int64, files map[string][]byte) (made int64, status int, code string) {
	key, b := w.computers[session].key, w.boxes[id]
	if do == "send" {
		switch {
		case b != nil || version != 0:
			return 0, 409, "changed"
		case key == to || !slices.Contains(w.links[key], repo) || !slices.Contains(w.links[to], repo):
			return 0, 403, "stranger"
		case len(files) != 1 || len(files["task"]) == 0:
			return 0, 400, "bad"
		}
		w.last++
		w.boxes[id] = &wireBox{from: key, to: to, repo: repo, version: w.last, files: files}
		return w.last, 200, ""
	}
	rule, ok := mayDo[do]
	switch {
	case !ok:
		return 0, 400, "bad"
	case b == nil || b.from != key && b.to != key:
		return 0, 409, "changed"
	case rule.who == "from" && b.from != key || rule.who != "from" && b.to != key:
		return 0, 409, "refused"
	case rule.who == "holder" && b.holder != session:
		return 0, 409, "held"
	case b.version != version:
		return 0, 409, "changed"
	case rule.needs != "" && b.files[rule.needs] == nil || rule.bars != "" && b.files[rule.bars] != nil:
		return 0, 409, "refused"
	case len(rule.brings) > 0 && len(files[rule.brings[0]]) == 0:
		return 0, 400, "bad"
	}
	for name, data := range files {
		if !slices.Contains(rule.brings, name) || len(data) == 0 {
			return 0, 400, "bad"
		} else if len(data) > pact.MostFile {
			return 0, 413, "large"
		}
	}
	if do == "drop" {
		delete(w.boxes, id)
		return version, 200, ""
	}
	left := maps.Clone(b.files)
	if do == "takeover" {
		left["result"] = b.files["saved"]
	}
	for _, name := range rule.drops {
		delete(left, name)
	}
	maps.Copy(left, files)
	if do == "claim" {
		b.holder = session
	}
	b.files, b.version = left, b.version+1
	w.last = max(w.last, b.version)
	return b.version, 200, ""
}

func (w *wire) knows(key string) bool {
	w.Lock()
	defer w.Unlock()
	return slices.ContainsFunc(slices.Collect(maps.Values(w.computers)), func(c *computer) bool { return c.key == key })
}

func (w *wire) set(change func()) {
	w.Lock()
	defer w.Unlock()
	change()
}

// has gives the names of the files in a box, or nothing when it is gone.
func (w *wire) has(id string) []string {
	w.Lock()
	defer w.Unlock()
	if w.boxes[id] == nil {
		return nil
	}
	return slices.Sorted(maps.Keys(w.boxes[id].files))
}

func (w *wire) count() int {
	w.Lock()
	defer w.Unlock()
	return len(w.boxes)
}

// during is how many questions the line gets in this time.
func (w *wire) during(d time.Duration) (n int) {
	w.set(func() { w.asked = 0 })
	time.Sleep(d)
	w.set(func() { n = w.asked })
	return n
}

// linked are ana and jan over the line, where ana's session stopped.
func linked(t *testing.T) (ana, jan *person, w *wire) {
	t.Helper()
	ps, w := people(t, "ana", "jan"), newWire(t)
	w.joins(ps...)
	return ps[0], ps[1], w
}

// patience is far more than a busy computer needs, and less than the minute after which the app looks again by itself.
const patience = 50 * time.Second

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(patience); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("not %s within %v", what, patience)
}

func TestTheKeyIsProvedOnceAndAgainWhenAsked(t *testing.T) {
	t.Parallel()
	ana, _, w := linked(t)
	l, err := ana.loaded().line()
	if err != nil {
		t.Fatal(err)
	}
	w.set(func() { w.computers["ana"].key, w.proofs = "", 0 })
	_, err = l.list("")
	w.set(func() {
		if err != nil || w.proofs != 1 {
			t.Errorf("%v after %d proofs", err, w.proofs)
		}
	})
	// A site that never believes me is not asked forever.
	w.set(func() { delete(w.computers, "ana"); w.asked = 0 })
	_, err = l.list("")
	w.set(func() {
		if err == nil || w.asked > 3 {
			t.Errorf("%v after %d questions", err, w.asked)
		}
	})
}

func TestTwoProgramsProveTheKeyAtOnce(t *testing.T) {
	t.Parallel()
	ana, _, w := linked(t)
	l, err := ana.loaded().line()
	if err != nil {
		t.Fatal(err)
	}
	w.set(func() { w.crossed = 2 })
	if err := l.prove(time.Now()); err != nil {
		t.Fatal(err)
	}
	w.set(func() { w.crossed = 99 }) // A key that is wrong does not become right.
	if err := l.prove(time.Now()); !refusedAs(err, "proof") {
		t.Fatal(err)
	}
}

func TestATaskStaysInGitWhenTheLineDoesNotReachItsPerson(t *testing.T) {
	t.Parallel()
	ps, w := people(t, "ana", "jan"), newWire(t)
	ana, jan := ps[0], ps[1]
	w.joins(ana)
	ana.wire = nil // Its tasks are in git.
	id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
	if ana.onRemote(id) == "" || w.has(id) != nil {
		t.Fatal("the task did not go through git")
	}
	// It stays there, also when both are linked before it is over.
	w.joins(jan)
	jan.agentDoes(finishes)
	says(t, jan.herdctrl("take", "--yes"), "Sent.")
	says(t, ana.brings(), "goal understood")
	if w.has(id) != nil {
		t.Error("the task lies in two places")
	}
	ana.wire = nil
}

func TestATaskThatMayHaveArrivedIsNotSentTwice(t *testing.T) {
	t.Parallel()
	ana, _, w := linked(t)
	// The change arrived, and only its answer is lost.
	w.set(func() { w.cut = "after" })
	id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
	if !slices.Equal(w.has(id), []string{"task"}) {
		t.Fatalf("the line has %v", w.has(id))
	}
	says(t, ana.herdctrl("pass", "jan", "--yes"), id)
	if w.count() != 1 || len(ana.branches("")) != 0 {
		t.Errorf("%d boxes on the line and %v in git", w.count(), ana.branches(""))
	}
}

func TestATaskTheLineDidNotTakeCanGoAgain(t *testing.T) {
	t.Parallel()
	ana, _, w := linked(t)
	w.set(func() { w.cut = "before" })
	out, err := ana.try("pass", "jan", "--yes")
	if err == nil {
		t.Fatal("the task went:\n" + out)
	}
	says(t, out, "not sent")
	if w.count() != 0 || len(ana.branches("")) != 0 {
		t.Fatal("the task went somewhere")
	}
	id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
	if w.has(id) == nil || len(ana.branches("")) != 0 {
		t.Error("the task did not go through the line")
	}
}

func TestWithoutTheLineANewTaskGoesThroughGit(t *testing.T) {
	t.Parallel()
	ana, jan, w := linked(t)
	w.set(func() { w.down = true })
	id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
	jan.agentDoes(finishes)
	says(t, jan.herdctrl("take", "--yes"), "Sent.")
	w.set(func() { w.down = false })
	if len(ana.branches("")) != 1 || w.has(id) != nil {
		t.Error("the task is not only in git")
	}
	says(t, ana.brings(), "goal understood")
}

func TestEachCarrierIsShownWithoutTheOther(t *testing.T) {
	t.Parallel()
	ana, jan, w := linked(t)
	w.set(func() { w.down = true })
	inGit := sent(t, ana.herdctrl("pass", "jan", "--yes"))
	w.set(func() { w.down = false })
	ana.session("s2", human("Draw the logo"), agentSays("Half done"))
	onLine := sent(t, ana.herdctrl("pass", "jan", "--session", "s2", "--yes"))
	j := jan.app()
	ids := func(v shown) (all []string) {
		for _, q := range v.Requests {
			all = append(all, q.ID)
		}
		slices.Sort(all)
		return all
	}
	j.do(order{Do: "add project", Path: jan.checkout})
	want := []string{inGit, onLine}
	slices.Sort(want)
	if got := ids(j.do(order{Do: "look"})); !slices.Equal(got, want) {
		t.Fatalf("shown %v, wanted %v", got, want)
	}

	w.set(func() { w.down = true })
	v := j.do(order{Do: "look"})
	if !slices.Equal(ids(v), want) {
		t.Errorf("without the line, shown %v", ids(v))
	}
	says(t, v.Problem, "can't be reached")

	w.set(func() { w.down = false })
	jan.git("config", "--unset-all", "url."+filepath.Join(filepath.Dir(jan.dir), "remote.git")+".insteadOf")
	jan.git("remote", "set-url", "origin", "https://github.com/acme/app.git")
	jan.git("config", "url."+filepath.Join(jan.dir, "nothing")+".insteadOf", hosted)
	var gone shown
	if status := j.post(order{Do: "look"}, &gone); status != 200 || !slices.Contains(ids(gone), onLine) || gone.Projects[0].Problem == "" {
		t.Errorf("without git: %d, %v, %+v", status, ids(gone), gone.Projects)
	}
}

func TestAnotherComputerOfMineGoesOn(t *testing.T) {
	t.Parallel()
	ana, jan, w := linked(t)
	id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
	jan.savesOften()
	jan.agentDoes(`echo started >> app.txt; echo $$ > "$AGENT_LOG.at"; exec sleep 600`)
	_, wait := jan.inWindow("take", "--yes")
	ana.saved(id, "started")

	// The cloud machine has the same key and another session.
	w.set(func() { w.computers["machine"] = &computer{machine: true} })
	other := *jan.loaded()
	other.home = t.TempDir()
	if err := other.write("cloud.json", Cloud{URL: w.URL, Session: "machine", Machine: true}); err != nil {
		t.Fatal(err)
	}
	r, err := other.checkout(jan.checkout)
	if err != nil {
		t.Fatal(err)
	}
	take := func() error {
		all, err := other.gather(r, false)
		if err != nil || len(all) != 1 || !other.elsewhere(&all[0]) || other.startsItself(&all[0]) {
			t.Fatalf("%v, %+v", err, all)
		}
		// The cloud's worker leaves this note when the laptop is away.
		if err := other.write(takenFile(&all[0]), map[string]any{"At": time.Now(), "Alone": true, "Project": r.top, "Box": digest(all[0].rawTask)}); err != nil {
			t.Fatal(err)
		}
		if other.elsewhere(&all[0]) {
			t.Error("the machine still leaves the task to the laptop")
		}
		return other.answer(&all[0], false, "")
	}
	if err := take(); err != nil {
		if err = take(); err != nil { // A save came in between.
			t.Fatal(err)
		}
	}
	says(t, wait(), "Stopped", "another computer of yours", "Nothing more was sent", "Your copy stays in")
	before := w.has(id)
	jan.agentDoes(finishes)
	j := jan.app()
	j.do(order{Do: "add project", Path: jan.checkout})
	if q := j.request("taken"); q.ID != id || !q.Elsewhere {
		t.Errorf("%+v", q)
	}
	if now := w.has(id); !slices.Equal(now, before) || slices.Contains(now, "result") {
		t.Errorf("the box went from %v to %v", before, now)
	}
}

// The machine calls itself the same each time that it starts, and yet its link is a new one.
func TestAMachineGoesOnAfterAnAnswer(t *testing.T) {
	t.Parallel()
	ana, jan, w := linked(t)
	jan.env = append(jan.env, "HERDCTRL_METER_EVERY=50ms")
	j := jan.app()
	j.adds()
	j.lets("ana", "start")
	j.stop()
	starts := func(session string) *running {
		if err := jan.loaded().write("cloud.json", Cloud{URL: w.URL, Session: session, Machine: true}); err != nil {
			t.Fatal(err)
		}
		return jan.app()
	}
	jan.agentDoes(`if [ -f .herdctrl/answer.md ] || [ -f asked.txt ]; then ` + finishes + `
else echo asked > asked.txt; echo 'Which colour?' > .herdctrl/question.md; fi`)
	id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
	j = starts("jan")
	eventually(t, "a question", func() bool { return slices.Contains(w.has(id), "question") })
	j.stop()
	ana.herdctrl("reply", id, "Green")
	w.set(func() { w.computers["later"] = w.computers["jan"]; delete(w.computers, "jan") })
	starts("later")
	eventually(t, "a result", func() bool { return slices.Contains(w.has(id), "result") })
}

func TestAMachineNeverChangesTheLink(t *testing.T) {
	t.Parallel()
	ana, jan, w := linked(t)
	w.set(func() { w.down = true })
	sent(t, ana.herdctrl("pass", "jan", "--yes")) // to git
	w.set(func() { w.down = false })
	a := jan.loaded()
	if err := a.write("cloud.json", Cloud{URL: w.URL, Session: "jan", Machine: true}); err != nil {
		t.Fatal(err)
	}
	was := readFile(t, filepath.Join(a.home, "cloud.json"))
	j := jan.app()
	v := j.do(order{Do: "add project", Path: jan.checkout})
	v = j.do(order{Do: "look"})
	if v.Cloud != nil || len(v.Requests) != 0 { // It cannot write to git, so it leaves the tasks there alone.
		t.Errorf("cloud %+v, requests %+v", v.Cloud, v.Requests)
	}
	j.stop()
	for _, change := range []func() error{a.unlinkCloud, func() error { return a.retryCloud(true) }, func() error { return a.syncCloud(v.Projects, true, time.Now()) }} {
		if err := change(); err != nil {
			t.Error(err)
		}
	}
	if a.linkCloud("K7QM-2XRD") == nil {
		t.Error("a machine linked itself")
	}
	if now := readFile(t, filepath.Join(a.home, "cloud.json")); now != was {
		t.Errorf("the link changed from %s to %s", was, now)
	}
}

// Whoever has the line can do no more than whoever can push.
func TestNothingFromTheLineIsBelieved(t *testing.T) {
	t.Parallel()
	ana, jan, w := linked(t)
	id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
	var good wireBox
	w.set(func() { good = *w.boxes[id] })
	all := func() []parcel {
		a := jan.loaded()
		r, err := a.checkout(jan.checkout)
		if err != nil {
			t.Fatal(err)
		}
		found, _ := a.gather(r, false)
		return found
	}
	if len(all()) != 1 {
		t.Fatal("the task did not come")
	}
	for name, change := range map[string]func(b *wireBox) string{
		"another project": func(b *wireBox) string { b.repo = "acme/other"; return id },
		"another id":      func(b *wireBox) string { return "0123456789abcdef" },
		"a path as id":    func(b *wireBox) string { return "../../../../key" },
		"a changed file": func(b *wireBox) string {
			b.files = map[string][]byte{"task": append([]byte{1}, b.files["task"]...)}
			return id
		},
		"a file too large":   func(b *wireBox) string { b.files = map[string][]byte{"task": make([]byte, pact.MostFile+1)}; return id },
		"a file of no kind":  func(b *wireBox) string { b.files = map[string][]byte{"../key": b.files["task"]}; return id },
		"a stranger's name":  func(b *wireBox) string { b.from = b.to; return id },
		"no version":         func(b *wireBox) string { b.version = 0; return id },
		"a claim by someone": func(b *wireBox) string { b.files = map[string][]byte{"claim": b.files["task"]}; return id },
	} {
		w.set(func() {
			b := good
			clear(w.boxes)
			w.boxes[change(&b)] = &b
		})
		if got := all(); len(got) != 0 {
			t.Errorf("%s: %+v", name, got)
		}
	}
	if len(jan.loaded().people) != 1 {
		t.Error("someone else is known now")
	}
}

func TestTheSessionFollowsNoRedirect(t *testing.T) {
	t.Parallel()
	asked := false
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked = true }))
	defer elsewhere.Close()
	site := httptest.NewServer(http.RedirectHandler(elsewhere.URL, http.StatusTemporaryRedirect))
	defer site.Close()
	c := Cloud{URL: site.URL, Session: "secret"}
	if _, err := c.request("GET", "/line/boxes", nil, 1<<20, time.Second, time.Second); err == nil || asked {
		t.Errorf("%v, and the other site was asked: %v", err, asked)
	}
}

func TestSealedFilesGoWhenTheirTaskIsOver(t *testing.T) {
	t.Parallel()
	ana, jan, w := linked(t)
	sent(t, ana.herdctrl("pass", "jan", "--yes"))
	jan.loaded().lookOnLine()
	folder := filepath.Join(jan.dir, "herdctrl", "line")
	kept, _ := os.ReadDir(folder)
	if len(kept) != 1 {
		t.Fatalf("%d files", len(kept))
	}
	file := filepath.Join(folder, kept[0].Name())
	if old := time.Now().Add(-time.Hour); os.Chtimes(file, old, old) != nil {
		t.Fatal("no old file")
	}
	jan.loaded().lookOnLine()
	if !exists(file) {
		t.Fatal("a file of an open task went")
	}
	w.set(func() { clear(w.boxes) })
	jan.loaded().lookOnLine()
	if exists(file) {
		t.Error("the file stays")
	}
}

func TestNewsFromTheLineIsLookedAtAtOnce(t *testing.T) {
	t.Parallel()
	ana, jan, w := linked(t)
	a, j := ana.app(), jan.app()
	a.adds()
	j.adds()
	time.Sleep(time.Second) // for the looks that these changes started

	id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
	eventually(t, "a request", func() bool {
		v := j.view()
		return len(v.Requests) == 1 && v.Requests[0].ID == id
	})
	jan.agentDoes(finishes)
	jan.herdctrl("take", "--yes")
	eventually(t, "a result", func() bool {
		v := a.view()
		return len(v.Tasks) == 1 && v.Tasks[0].State == "back"
	})

	// Without news it only waits, once the looks from before are over, and after a failure it comes back by itself.
	eventually(t, "quiet without news", func() bool { return w.during(2*time.Second) <= 4 })
	w.set(func() { w.down = true })
	eventually(t, "quiet while the line is down", func() bool { return w.during(3*time.Second) <= 14 })
	w.set(func() { w.down = false; clear(w.boxes) })
	eventually(t, "empty", func() bool { return len(j.view().Requests) == 0 })
}

func TestNothingTalksToTheCloudWithoutALink(t *testing.T) {
	t.Parallel()
	ps, w := people(t, "ana", "jan"), newWire(t)
	ana, jan := ps[0], ps[1]
	for _, p := range ps {
		p.env = append(p.env, "HERDCTRL_CLOUD="+w.URL)
	}
	a := ana.app()
	a.do(order{Do: "add project", Path: ana.checkout})
	sent(t, ana.herdctrl("pass", "jan", "--yes"))
	jan.agentDoes(finishes)
	jan.herdctrl("take", "--yes")
	a.task("back")
	time.Sleep(1500 * time.Millisecond)
	w.set(func() {
		if w.asked != 0 {
			t.Errorf("%d questions", w.asked)
		}
	})
}

func TestTheAppSaysThatTheCloudForgotIt(t *testing.T) {
	t.Parallel()
	ana, _, w := linked(t)
	ana.env = append(ana.env, "HERDCTRL_CLOUD="+w.URL)
	a := ana.app()
	w.set(func() { delete(w.computers, "ana") })
	a.until("unlinked", func(v CloudView) bool {
		return !v.Linked && strings.Contains(v.Problem, "no longer knows this computer")
	})
	eventually(t, "silent after that", func() bool { return w.during(2*time.Second) == 0 }) // One question may still be on its way.
}

// signs gives people of a team the cloud, where each showed their account.
func (w *wire) signs(all ...*running) {
	for _, r := range all {
		login := r.p.name
		w.set(func() { w.shows(r.p.loaded().key, login) })
		w.joins(r.p)
	}
}

func (r *running) gists() (n int) {
	r.p.t.Helper()
	files, _ := filepath.Glob(filepath.Join(strings.TrimPrefix(r.p.env[len(r.p.env)-1], "GH_HUB="), "*.gist"))
	for _, f := range files {
		if data, _ := os.ReadFile(f); strings.Contains(string(data), r.p.loaded().key) {
			n++
		}
	}
	return n
}

func (r *running) github() Account { return r.p.loaded().github }

func TestNobodyNeedsAGistOnTheLine(t *testing.T) {
	t.Parallel()
	ana, eve, bob := team(t)
	w := newWire(t)

	// The link that is out says who ana is on GitHub, so her gist stays until it is used.
	link := ana.do(order{Do: "invite", Place: acme, Label: "Bob"}).Link
	w.signs(ana, eve)
	ana.do(order{Do: "look"})
	time.Sleep(time.Second)
	if ana.gists() != 1 {
		t.Fatal("the gist went while an invitation needs it")
	}
	bob.do(order{Do: "join", Link: link})
	if v := ana.do(order{Do: "look"}); v.person("bob") == nil {
		t.Fatalf("%+v", v.People)
	}
	time.Sleep(time.Second)
	if ana.gists() != 1 {
		t.Fatal("the gist went although bob is not on the line")
	}
	w.signs(bob)
	for _, r := range []*running{ana, eve, bob} {
		eventually(t, r.p.name+"'s gist gone", func() bool {
			r.do(order{Do: "look"})
			return r.gists() == 0 && r.github().Gist == ""
		})
		if v := r.do(order{Do: "look"}); !v.SignedIn || v.Login != r.p.name {
			t.Errorf("%s is signed out: %+v", r.p.name, v.View)
		}
	}

	// Inviting by name works all the same, and so does signing in.
	ana.do(order{Do: "ask", Label: "eve"})
	asks := eve.do(order{Do: "look"}).Asks
	if len(asks) != 1 || asks[0].GitHub != "ana" {
		t.Fatalf("%+v", asks)
	}
	eve.do(order{Do: "join", Link: asks[0].Link})
	if p := ana.do(order{Do: "look"}).person("eve"); p == nil || p.GitHub.Login != "eve" || p.Key != eve.p.key() {
		t.Fatalf("%+v", p)
	}
	eve.do(order{Do: "sign out"})
	w.signs(eve)
	if v := eve.do(order{Do: "sign in"}); !v.SignedIn {
		t.Error("eve could not sign in again")
	}

	// A link that anyone can get does not say what only the line can check.
	l, err := parseLink(ana.do(order{Do: "invite", Place: acme, Label: "Zoe"}).Link)
	if err != nil || l.GitHub != "" {
		t.Errorf("%+v %v", l, err)
	}

	// Without the cloud nothing says who I am any more, until I sign in again.
	if v := eve.do(order{Do: "unlink cloud"}); v.SignedIn {
		t.Error("still signed in")
	}
	if v := eve.do(order{Do: "sign in"}); !v.SignedIn {
		t.Error("eve could not sign in without the cloud")
	}
}

func TestWithoutAGistOnlyTheLineCanInviteByName(t *testing.T) {
	t.Parallel()
	ana, eve, _ := team(t)
	w := newWire(t)
	w.signs(ana)
	eventually(t, "ana's gist gone", func() bool { ana.do(order{Do: "look"}); return ana.gists() == 0 && ana.github().Gist == "" })
	eve.do(order{Do: "ask", Label: "ana"})
	asks := ana.do(order{Do: "look"}).Asks
	if len(asks) != 1 {
		t.Fatalf("%+v", asks)
	}
	if _, problem := ana.ask(order{Do: "join", Link: asks[0].Link}); !strings.Contains(problem, "or to send you an invitation link") {
		t.Errorf("got %q", problem)
	}
	// While the line is away, nobody can say who I am.
	w.set(func() { w.down = true })
	if _, problem := ana.ask(order{Do: "sign in"}); !strings.Contains(problem, "can't be reached") {
		t.Errorf("got %q", problem)
	}
}

func TestTheLineTellsAnOldKeyFromTheNewOne(t *testing.T) {
	t.Parallel()
	ana, eve, bob := team(t)
	w := newWire(t)
	w.signs(ana, eve)
	a := ana.p.loaded()
	if who, err := a.confirm("eve", eve.p.loaded().key, true); err != nil || who.Old || who.Login != "eve" {
		t.Errorf("%+v %v", who, err)
	}
	if who, err := a.confirm("", eve.p.loaded().key, false); err != nil || who.Login != "eve" {
		t.Errorf("%+v %v", who, err)
	}
	for _, r := range []*running{bob, ana} { // Nobody said so, or it is my own.
		if who, err := a.confirm("", r.p.loaded().key, true); !errors.Is(err, errNotFound) {
			t.Errorf("%+v %v", who, err)
		}
	}
	// The line gives no key to someone else than a gist does.
	for name, who := range map[string]Account{"bob " + eve.p.loaded().key: {Login: "bob", ID: 3098}, "eve oldkey": w.accounts[eve.p.loaded().key]} {
		_, _ = confirms.get(name, true, func() (Account, error) { return who, nil })
	}
	if who, err := a.confirm("bob", eve.p.loaded().key, false); !errors.Is(err, errNotFound) {
		t.Errorf("%+v %v", who, err)
	}
	if who, err := a.confirm("eve", "oldkey", false); err != nil || !who.Old {
		t.Errorf("a key that the line replaced counts: %+v %v", who, err)
	}
}

func TestTheLineSaysWhomToAsk(t *testing.T) {
	t.Parallel()
	ps, w := people(t, "ana", "jan", "eve"), newWire(t)
	w.joins(ps...)
	if err := ps[2].loaded().setName("eve"); err != nil {
		t.Fatal(err)
	}
	ps[0].knows(ps[2])
	a := ps[0].loaded()
	next := func(want string) {
		t.Helper()
		if p, _ := a.next(nil, "s", "claude", time.Now(), "github.com/acme/app"); p.Name != want {
			t.Errorf("%s, not %s", p.Name, want)
		}
	}
	first, second := a.people[0], a.people[1]
	next(first.Name)
	w.set(func() { w.route = []string{"someone else", second.Key, first.Key} })
	next(second.Name)
	w.set(func() { w.route = []string{second.Key} })
	next(second.Name)
	// My own rules have the last word.
	a.people[1].Rule.Skip = true
	next(first.Name)
	a.people[1].Rule.Skip = false
	w.set(func() { w.down = true })
	next(first.Name)
}
