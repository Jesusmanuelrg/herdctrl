package main

import (
	"bytes"
	"cmp"
	"crypto/hmac"
	"crypto/hpke"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"herdctrl/internal/pact"
)

// Someone with several computers has one key, and each of them holds it. A new one gets it from one that has it, sealed for a
// key that the new one makes for this. The person types a code from the new one into the other, which keeps the cloud from
// putting a key or an identity of its own in between.

const (
	joinInfo   = "herdctrl join"
	codeSigns  = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ"
	codeSize   = 12
	codeRounds = 600_000
	stillEvery = 15 * time.Second // while nobody asks anything
)

var (
	computerID  = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	errNotCode  = sorry("that is not the code")
	errNotMine  = sorry("the answer did not come from your other computer, so nothing changed here. Try again")
	errOpenHere = sorry("finish or take back your open tasks here first")
	errCodeOver = sorry("that code is over, because it lasts 10 minutes")
)

// Computer is one of mine, as the line tells of it.
type Computer struct {
	ID, Name, System, Version string
	Here, This                bool
	Agents                    []AgentThere
}

// AgentThere is an agent on a computer of mine. Plan is a word such as Max. Out says that a limit or a missing login keeps it
// from a teammate's task now.
type AgentThere struct {
	Agent string `json:"agent"`
	Plan  string `json:"plan"`
	Out   bool   `json:"out"`
}

// Newcomer is a computer that asks to become one of mine.
type Newcomer struct {
	ID, System    string
	Public, Check []byte `json:",omitempty"`
}

// known leaves out what does not look as it must.
func (c Computer) known() Computer {
	c.Name, c.System, c.Version = plainName(c.Name), kindOf(c.System), plainName(c.Version)
	c.Agents = slices.DeleteFunc(slices.Clone(c.Agents), func(g AgentThere) bool { return !isPlan(g.Agent) || !pact.PlanWord.MatchString(g.Plan) })
	return c
}

func plainName(name string) string {
	runes := []rune(strings.TrimSpace(clean(strings.ReplaceAll(name, "\n", " "))))
	return string(runes[:min(len(runes), pact.MostName)])
}

func kindOf(system string) string {
	switch strings.ToLower(system) {
	case "darwin", "mac", "macos":
		return "Mac"
	case "windows":
		return "Windows"
	case "linux":
		return "Linux"
	}
	return ""
}

// asker is the question of this computer to my others. Only memory holds it, and the code with it. After it is over, a new one
// waits until the person wants it, so that nobody can make this computer ask again and again.
type asker struct {
	session string // none before the first question
	code    string
	secret  []byte // from the code. Whoever has it knows the code
	private hpke.PrivateKey
	public  []byte
	until   time.Time
	over    bool
}

// JoinView is what this computer shows while it waits for that yes. Without a code, the person can have one.
type JoinView struct {
	Code    string
	Asking  bool // the code is there, or on its way
	Problem string
}

// codeSecret takes long on purpose, so that nobody can try all codes while one lasts.
func codeSecret(code string, account int64, public []byte) ([]byte, error) {
	salt := append(fmt.Appendf(nil, "%s\n%d\n", joinInfo, account), public...)
	return pbkdf2.Key(sha256.New, code, salt, codeRounds, 32)
}

func proves(secret []byte, what string) []byte {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(joinInfo + " " + what))
	return mac.Sum(nil)
}

func newAsker(session string, account int64, now time.Time) (*asker, error) {
	private, err := hpke.MLKEM768X25519().GenerateKey()
	if err != nil {
		return nil, err
	}
	raw := make([]byte, codeSize)
	_, _ = rand.Read(raw)
	for i := range raw {
		raw[i] = codeSigns[int(raw[i])%len(codeSigns)]
	}
	k := &asker{session: session, code: string(raw), private: private, public: private.PublicKey().Bytes(), until: now.Add(pact.CodeLasts)}
	k.secret, err = codeSecret(k.code, account, k.public)
	return k, err
}

// typed is a code as the person typed it, or nothing when it cannot be one.
func typed(code string) string {
	code = strings.Map(func(r rune) rune {
		if r == '-' || r == ' ' {
			return -1
		}
		return r
	}, strings.ToUpper(strings.TrimSpace(code)))
	if len(code) != codeSize || strings.Trim(code, codeSigns) != "" {
		return ""
	}
	return code
}

// handed is what an approved computer gives a new one. Version and Sum are those of the note, so that the cloud cannot give
// the new one an older note afterwards.
type handed struct {
	Answer  []byte `json:"answer"`
	Key     []byte `json:"key"`
	Note    Note   `json:"note"`
	Version int64  `json:"version,omitempty"`
	Sum     string `json:"sum,omitempty"`
}

// handTo seals who I am for a newcomer, when the code that the person typed is the one that it shows.
func handTo(n Newcomer, code string, account int64, seed []byte, knows Knows) ([]byte, error) {
	if code = typed(code); code == "" {
		return nil, errNotCode
	}
	secret, err := codeSecret(code, account, n.Public)
	if err != nil {
		return nil, err
	}
	if !hmac.Equal(proves(secret, "asks"), n.Check) {
		return nil, errNotCode
	}
	public, err := hpke.MLKEM768X25519().NewPublicKey(n.Public)
	if err != nil {
		return nil, err
	}
	text, err := json.Marshal(handed{proves(secret, "answers"), seed, knows.Note, knows.Version, knows.Sum})
	if err != nil {
		return nil, err
	}
	return hpke.Seal(public, hpke.HKDFSHA256(), hpke.ChaCha20Poly1305(), []byte(joinInfo), text)
}

func (k *asker) opens(sealed []byte, now time.Time) (got handed, err error) {
	if now.After(k.until) {
		return got, errCodeOver
	}
	var is struct {
		handed
		Note json.RawMessage `json:"note"`
	}
	text, err := hpke.Open(k.private, hpke.HKDFSHA256(), hpke.ChaCha20Poly1305(), []byte(joinInfo), sealed)
	if err != nil || json.Unmarshal(text, &is) != nil || !hmac.Equal(is.Answer, proves(k.secret, "answers")) || len(is.Key) != seedSize || is.Version < 0 {
		return got, errNotMine
	}
	got = is.handed
	if got.Note, err = readsNote(is.Note); errors.Is(err, errNote) {
		err = errNotMine
	}
	return got, err
}

// Joined is who this computer is about to be, in join.json. It is there from the moment that is decided until everything is
// in its place, so that whatever ends herdctrl in between, the next one goes on with it.
type Joined struct {
	Key     []byte
	Knows   Knows
	Before  string // the folder for what was here
	Session string // that got the yes
	New     bool   // the key is another one than before
	Anew    bool   // nobody else has it, and the cloud has to hear so
	Over    Over   `json:",omitzero"` // the key before it, when Anew
}

// finishJoin goes on with a join that something ended in the middle.
func (a *app) finishJoin() error {
	if !exists(filepath.Join(a.home, joinFile)) {
		return nil
	}
	file, err := a.alone()
	if err != nil {
		return err
	}
	defer file.Close()
	var j Joined
	if err := a.read(joinFile, &j); err != nil {
		return err
	}
	if len(j.Key) == 0 { // Another herdctrl was faster.
		return nil
	}
	return a.become(j)
}

// joinAs decides who this computer is from now on, and makes it so.
func (a *app) joinAs(j Joined, now time.Time) error {
	file, err := a.alone()
	if err != nil {
		return err
	}
	defer file.Close()
	j.New = !bytes.Equal(j.Key, a.me.seed)
	j.Before = "before-" + now.Format(time.DateOnly)
	for n := 2; exists(filepath.Join(a.home, j.Before)); n++ {
		j.Before = fmt.Sprintf("before-%s-%d", now.Format(time.DateOnly), n)
	}
	if err := a.write(joinFile, j); err != nil {
		return err
	}
	return a.become(j)
}

func (a *app) become(j Joined) error {
	for _, step := range a.becoming(j) {
		if err := step(); err != nil {
			return err
		}
	}
	return nil
}

// becoming are the steps to be who join.json says. Any of them can run twice. The key comes after everything that belongs to
// it, and the file goes last.
func (a *app) becoming(j Joined) []func() error {
	at := func(parts ...string) string { return filepath.Join(append([]string{a.home}, parts...)...) }
	return []func() error{
		func() error { return a.keepBefore(j) },
		func() error {
			if !j.New { // Then my open tasks and invitations go on.
				return nil
			}
			open, err := a.openFiles()
			for _, name := range open {
				err = errors.Join(err, os.Remove(at(name)))
			}
			return err
		},
		func() error { return a.write(peersFile, j.Knows.Note.tidy().Peers) },
		func() error { return a.write(peopleFile, j.Knows.Note.tidy().People) },
		func() error { return a.write(removedFile, j.Knows.Note.tidy().Removed) },
		func() error { // Which login a loan was from can be told only with the key it was written with.
			return a.changeLoans(func(l *Loan) bool {
				had := l.Account
				l.Account = "" // Now it counts for each login of its agent.
				return had != ""
			})
		},
		func() error {
			mine := defaults()
			if err := a.read(settingsFile, &mine); err != nil {
				return err
			}
			j.Knows.Note.tidy().into(&mine)
			return a.write(settingsFile, mine)
		},
		func() error {
			me, err := identityOf(j.Key)
			if err != nil {
				return err
			}
			who := j.Knows.Note.GitHub.named()
			who.Key = keyOf(me.public)
			return a.write(gitHubFile, who)
		},
		func() error { return a.write(sharedFile, j.Knows) },
		func() error { return a.keepOver(j.Over) },
		func() error {
			c, err := a.cloud()
			if err != nil || c.Session != j.Session {
				return err
			}
			c.Asks, c.Anew, c.Sent = false, j.Anew, ""
			return a.write(cloudFile, c)
		},
		func() error { return writeFile(at(keyFile), []byte(base64.StdEncoding.EncodeToString(j.Key))) },
		func() error { return os.Remove(at(joinFile)) },
	}
}

// openFiles are my open tasks and invitations. They mean nothing to another key.
func (a *app) openFiles() (names []string, err error) {
	handoffs, err := a.handoffs()
	for _, h := range handoffs {
		if h.open() {
			names = append(names, record(handoffsDir, h.ID))
		}
	}
	invites, _ := os.ReadDir(filepath.Join(a.home, invitesDir))
	for _, f := range invites {
		names = append(names, filepath.Join(invitesDir, f.Name()))
	}
	return names, err
}

// keepBefore copies what a join replaces. The folder has its name only once everything is in it.
func (a *app) keepBefore(j Joined) error {
	to := filepath.Join(a.home, j.Before)
	if exists(to) {
		return nil
	}
	names := slices.Concat(pact.IdentityFiles, []string{removedFile, sharedFile})
	if j.New {
		open, err := a.openFiles()
		if err != nil {
			return err
		}
		names = append(names, open...)
	}
	made, err := os.MkdirTemp(a.home, ".new-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(made)
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(a.home, name))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err == nil {
			err = writeFile(filepath.Join(made, name), data)
		}
		if err != nil {
			return err
		}
	}
	return os.Rename(made, to)
}

// openHere says why this computer cannot get another key yet. A task that went over the line under the old one can no longer
// be reached, so it does not count.
func (s *server) openHere(a *app) error {
	handoffs, err := a.handoffs()
	if err != nil {
		return err
	}
	s.showing.Lock()
	defer s.showing.Unlock()
	if slices.ContainsFunc(handoffs, func(h Handoff) bool { return h.open() && !h.Line }) ||
		slices.ContainsFunc(s.view.Requests, func(q Request) bool { return slices.Contains([]string{"taken", "running", "asking"}, q.State) }) {
		return errOpenHere
	}
	return nil
}

// askOthers is one step of a new computer on its way to be one of mine: it asks, waits for a moment, or takes the yes.
func (s *server) askOthers() (rest time.Duration) {
	a, err := load(true)
	if err != nil {
		return time.Minute
	}
	c, err := a.cloud()
	if err != nil || !c.Asks {
		return 0
	}
	s.showing.Lock()
	k, ready := s.asker, !s.view.Looking
	idle := !ready || k == nil || k.over // The first look says which tasks are open. After that it waits for the person.
	due := idle && time.Since(s.askedStill) > stillEvery
	if due {
		s.askedStill = time.Now()
	}
	s.showing.Unlock()
	if idle {
		if due { // It can be out in the meantime.
			if _, err := c.joinState(0); errors.Is(err, errUnlinked) {
				_ = a.lostCloud(c.Session)
				s.lookSoon()
			}
		}
		return time.Second
	}
	if k.session != c.Session {
		if !exists(filepath.Join(a.home, sharedFile)) { // One that had the key of my others may get the same one again.
			err = s.openHere(a)
		}
		if err == nil {
			k, err = c.asks()
		}
		s.show(c, k, err)
		return 2 * time.Second
	}
	switch err = s.hears(a, c, k); {
	case err == nil:
		s.show(c, k, nil)
		return 0
	case errors.Is(err, errUnlinked):
		_ = a.lostCloud(c.Session)
		s.lookSoon()
	default:
		s.show(c, k, err)
	}
	return 2 * time.Second
}

var (
	errNone   = sorry("your other computers no longer see that code")
	errSaidNo = sorry("your other computer said that this is not you")
)

// show keeps the question of this computer, unless the person started over in the meantime. What cannot be mended by trying
// again ends it.
func (s *server) show(c Cloud, k *asker, problem error) {
	s.showing.Lock()
	defer s.showing.Unlock()
	if s.asker == nil || s.asker.session != "" && s.asker != k {
		return
	}
	s.askProblem = ""
	if problem != nil {
		s.askProblem = explain(s.home, problem)
	}
	if k == nil || k.session != c.Session {
		k = &asker{over: !errors.Is(problem, errAway)}
	} else if problem != nil && slices.ContainsFunc([]error{errNotMine, errSaidNo, errNone, errCodeOver, errNewer, errOpenHere}, func(end error) bool { return errors.Is(problem, end) }) {
		k.over = true
	}
	s.asker = k
}

func (s *server) wantCode() {
	s.showing.Lock()
	defer s.showing.Unlock()
	s.asker, s.askProblem = &asker{}, ""
}

type joinState struct {
	State   string
	Sealed  []byte
	Account Account
}

func (c Cloud) joinState(wait time.Duration) (got joinState, err error) {
	path := "/line/join"
	if wait >= time.Second {
		path += fmt.Sprint("?wait=", int(wait.Seconds()))
	}
	answer, err := c.request("GET", path, nil, 3*pact.MostNote, remoteLimit+wait, lineLimit)
	if err == nil {
		err = understand(answer, &got)
	}
	got.Account = got.Account.named()
	return got, err
}

func (c Cloud) asks() (*asker, error) {
	now, err := c.joinState(0)
	if err != nil {
		return nil, err
	}
	if now.Account.ID == 0 {
		return nil, sorry("herdctrl.com does not know this computer yet. Try again in a minute")
	}
	k, err := newAsker(c.Session, now.Account.ID, time.Now())
	if err == nil {
		err = c.post("/line/join", map[string][]byte{"public": k.public, "check": proves(k.secret, "asks")}, nil)
	}
	if err != nil {
		return nil, err
	}
	return k, nil
}

func (s *server) hears(a *app, c Cloud, k *asker) error {
	if time.Now().After(k.until) {
		return errCodeOver
	}
	got, err := c.joinState(min(pact.Wait, time.Until(k.until)))
	if err != nil {
		return err
	}
	switch got.State {
	case "no":
		return errSaidNo
	case "yes":
	case "open":
		return nil
	default:
		return errNone
	}
	is, err := k.opens(got.Sealed, time.Now())
	if err != nil {
		return err
	}
	if is.Note.GitHub.ID == 0 {
		is.Note.GitHub = got.Account
	}
	s.working.Lock() // A look works with who I was.
	defer s.working.Unlock()
	cloudBusy.Lock()
	defer cloudBusy.Unlock()
	now, err := a.cloud()
	if err != nil || now.Session != c.Session || !now.Asks { // The person chose something else since.
		return err
	}
	if bytes.Equal(is.Key, a.me.seed) {
		if err := a.comesBack(now, is); err != nil {
			return err
		}
		s.joined()
		return nil
	}
	if err := s.openHere(a); err != nil {
		return err
	}
	var again []string
	for _, p := range a.people {
		if !slices.ContainsFunc(is.Note.People, func(o Person) bool { return o.Key == p.Key || o.GitHub.ID != 0 && o.GitHub.ID == p.GitHub.ID }) {
			again = append(again, p.Name)
		}
	}
	if err := a.joinAs(Joined{Key: is.Key, Session: c.Session,
		Knows: Knows{Computer: random(), Version: is.Version, Sum: is.Sum, Session: digest([]byte(c.Session)), Note: is.Note, Again: again}}, time.Now()); err != nil {
		return err
	}
	s.joined()
	return nil
}

// comesBack is for a computer that has the key of my others already. It keeps everything, and takes in what they changed.
func (a *app) comesBack(c Cloud, is handed) error {
	noting.Lock()
	defer noting.Unlock()
	done, err := a.change()
	if err != nil {
		return err
	}
	defer done()
	knows, err := a.knows()
	if err != nil {
		return err
	}
	if is.Version > knows.Version {
		knows, err := a.arrived(knows, is.Version, is.Note)
		if err != nil {
			return err
		}
		mine, err := a.note(knows, time.Now())
		if err == nil {
			err = a.takeNote(merge(knows.Note, mine, is.Note).pruned(time.Now()))
		}
		if err != nil {
			return err
		}
		knows.Version, knows.Sum, knows.Note = is.Version, is.Sum, is.Note
		if err := a.write(sharedFile, knows); err != nil {
			return err
		}
	}
	c.Asks, c.Sent = false, ""
	return a.write(cloudFile, c)
}

// joined shows the cloud that this computer has the key now. Only that makes it one of mine, and waitOnLine tries it again.
func (s *server) joined() {
	s.showing.Lock()
	s.asker, s.askProblem = nil, ""
	s.showing.Unlock()
	go func() {
		if now, err := load(true); err == nil {
			if l, _ := now.line(); l != nil && l.prove(time.Now()) == nil {
				_ = now.showKey() // The next look tries again.
			}
		}
		s.lookSoon()
	}()
}

// joinView is missing on a computer that waits for nothing. Whoever calls it holds showing.
func (s *server) joinView() *JoinView {
	if s.view.Cloud == nil || !s.view.Cloud.Asks {
		return nil
	}
	v := &JoinView{Problem: s.askProblem, Asking: s.asker != nil && !s.asker.over}
	if k := s.asker; v.Asking && k.code != "" {
		v.Code = k.code[:4] + "-" + k.code[4:8] + "-" + k.code[8:]
	}
	return v
}

// startAnew makes this my only computer, with a key that no other one ever had. So it is also for when one was stolen.
func (s *server) startAnew(a *app) error {
	if err := s.newKey(a); err != nil {
		return err
	}
	if now, err := load(true); err == nil {
		_ = now.goAnew() // If the cloud can't hear it now, waitOnLine tries again.
	}
	s.lookSoon() // The people who are not on the line hear it from a look.
	return nil
}

func (s *server) newKey(a *app) error {
	s.working.Lock()
	defer s.working.Unlock()
	if !holdCloud() {
		return errCloudBusy
	}
	defer cloudBusy.Unlock()
	c, err := a.cloud()
	if err != nil || c.Session == "" || c.Machine {
		return errors.Join(err, sorry("sign in with GitHub first"))
	}
	if _, err := c.joinState(0); err != nil { // Better now than halfway.
		return err
	}
	s.watcher.auto.stop()
	knows, err := a.knows()
	if err != nil {
		return err
	}
	n, err := a.note(knows, time.Now())
	if err != nil {
		return err
	}
	seed := make([]byte, seedSize)
	_, _ = rand.Read(seed)
	me, err := identityOf(seed)
	if err != nil {
		return err
	}
	over, err := a.lastWords(keyOf(me.public), time.Now())
	if err != nil {
		return err
	}
	n.Lent = map[string][]Loan{}
	for _, p := range n.People { // They keep their rules. Whoever has the old computer has what we agreed on, too.
		n.Peers[p.Key] = Peer{Public: n.Peers[p.Key].Public}
	}
	if err := a.joinAs(Joined{Key: seed, Session: c.Session, Anew: true, Over: over, Knows: Knows{Computer: random(), Note: n}}, time.Now()); err != nil {
		return err
	}
	s.showing.Lock()
	s.asker, s.askProblem = nil, ""
	s.showing.Unlock()
	return nil
}

// goAnew tells the cloud that this computer has a new key and my others are out. The key is here for good, so whatever ends
// herdctrl in between, waitOnLine goes on with it.
func (a *app) goAnew() error {
	l, err := a.line()
	if l == nil {
		return err
	}
	if err := l.prove(time.Now()); err != nil {
		return err
	}
	if err := l.post("/line/join/anew", struct{}{}, nil); err != nil && !refusedAs(err, pact.Refused) { // That means it heard so before, and only its answer got lost.
		return err
	}
	if err := a.changeCloud(l.Session, func(c *Cloud) { c.Anew, c.Asks = false, false }); err != nil {
		return err
	}
	_ = a.showKey() // The next look tries again.
	return nil
}

// again says whether this person and I have to connect again before we send each other anything.
func (a *app) again(p Person) bool { return a.held(p) || len(a.peers[p.Key].Secrets) == 0 }

// held says whether someone else may have the key that I know for this person.
func (a *app) held(p Person) bool { return p.Held != "" || len(a.maybe(p)) > 0 }

// stopped says why nothing goes between this person and me, if that is so.
func (a *app) stopped(p Person) error {
	one := a.maybe(p)
	switch {
	case len(one) > 0:
		return sorryf("first say whether %s is the %s you know, on a new computer: in herdctrl, or with herdctrl same", one[0].Name, p.Name)
	case p.Held != "":
		return sorryf("%s has herdctrl on a new computer. Connect with them again first", p.Name)
	case a.again(p):
		return sorryf("connect with %s again first. They have herdctrl on a new computer, or you do", p.Name)
	}
	return nil
}

// holdPeople stops the keys of people whom the line now names with another one. Perhaps their computer was stolen. It takes no
// new key from the line, which could name one of its own. Whoever came with a link gets their number here, while the line still
// names the key that I know.
func (a *app) holdPeople(has online) (news bool, err error) {
	next := slices.Clone(a.people)
	for i, p := range next {
		who := has.People[p.Key]
		if p.GitHub.ID == 0 && who.ID != 0 && !slices.ContainsFunc(next, func(o Person) bool { return o.GitHub.ID == who.ID }) {
			next[i].GitHub = who
		}
		if p.GitHub.ID == 0 || p.Held != "" {
			continue
		}
		for _, key := range slices.Sorted(maps.Keys(has.People)) {
			if key != p.Key && isKey(key) && has.People[key].ID == p.GitHub.ID {
				next[i].Held = key
				break
			}
		}
	}
	if alike(next, a.people) {
		return false, nil
	}
	done, err := a.change()
	if err != nil {
		return false, err
	}
	defer done()
	for i, p := range a.people { // Someone may have changed since.
		if n := slices.IndexFunc(next, func(o Person) bool { return o.Key == p.Key }); n >= 0 {
			a.people[i].Held = next[n].Held
			if p.GitHub.ID == 0 {
				a.people[i].GitHub = next[n].GitHub
			}
		}
	}
	return true, a.savePeople()
}

// stillAgain are the names of those who were only on this computer before it joined my others, until we connect again.
func (a *app) stillAgain(names []string) []string {
	return some(names, func(name string) bool {
		return !slices.ContainsFunc(a.people, func(p Person) bool { return p.Name == name })
	})
}

func (a *app) onlyBefore() []string {
	knows, _ := a.knows() // What is wrong with it, the look says.
	return a.stillAgain(knows.Again)
}

// saidAgain is me saying that I know.
func (a *app) saidAgain() error {
	noting.Lock()
	defer noting.Unlock()
	knows, err := a.knows()
	if err != nil || len(knows.Again) == 0 {
		return err
	}
	knows.Again = nil
	return a.write(sharedFile, knows)
}

// newcomer answers a computer that asks to be one of mine. Without a code, it is a no.
func (a *app) newcomer(id, code string) error {
	l, err := a.line()
	if l == nil {
		return errors.Join(err, errUnlinked)
	}
	has := l.heard()
	n, who := has.Joining, cmp.Or(a.github.ID, has.Me.ID)
	if n == nil || n.ID != id {
		return sorry("that computer no longer asks. Look at the code there again")
	}
	in := map[string]any{"no": true}
	if code != "" {
		if _, err := a.syncNote(l, time.Now()); err != nil && !errors.Is(err, errAway) {
			return err
		}
		knows, err := a.knows()
		if err != nil {
			return err
		}
		if knows.Version == 0 {
			if knows.Note, err = a.note(knows, time.Now()); err != nil {
				return err
			}
		}
		if knows.Note.GitHub.ID == 0 {
			knows.Note.GitHub = Account{Login: a.github.Login, ID: a.github.ID}
		}
		sealed, err := handTo(*n, code, who, a.me.seed, knows)
		if err != nil {
			return err
		}
		in = map[string]any{"sealed": sealed}
	}
	if err = l.tell("/line/join/"+url.PathEscape(id), in, nil); err != nil {
		return err
	}
	_, _ = l.list("") // So that the page no longer asks.
	return nil
}

// computer renames or removes one of my computers.
func (a *app) computer(id, do string, in any) error {
	l, err := a.line()
	if l == nil {
		return errors.Join(err, errUnlinked)
	}
	if !computerID.MatchString(id) {
		return sorry("that is not a computer")
	}
	if err = l.tell("/api/computers/"+url.PathEscape(id)+"/"+do, in, nil); err == nil {
		_, _ = l.list("")
	}
	return err
}

// computers are mine as the line last told of them, and the one that asks to be one.
func (a *app) computers() ([]Computer, *Newcomer) {
	l, _ := a.line()
	if l == nil || l.Machine {
		return nil, nil
	}
	has := l.heard()
	if n := has.Joining; n != nil {
		return has.Computers, &Newcomer{ID: n.ID, System: n.System}
	}
	return has.Computers, nil
}

// several says whether I have another computer that is approved.
func (o online) several() bool {
	return slices.ContainsFunc(o.Computers, func(c Computer) bool { return !c.This })
}

// otherCan says whether another computer of mine could do a task for this person now. My rules are the same there. What it
// lends and what is left there is in Out.
func (o online) otherCan(p Person, s Settings, loans []Loan, now time.Time) bool {
	return slices.ContainsFunc(o.Computers, func(c Computer) bool {
		return !c.This && c.Here && slices.ContainsFunc(c.Agents, func(g AgentThere) bool {
			if g.Out || !lends(agentOf(g.Agent)) {
				return false
			}
			s.Lend = map[string]float64{g.Agent: 100}
			_, why := allowance(p, s, Usage{Agent: g.Agent, there: true}, loans, now)
			return why == ""
		})
	})
}

// agentsHere is what my other computers and my dashboard hear about this one.
func (a *app) agentsHere(views []AgentView, loans []Loan, now time.Time) []AgentThere {
	anyone := Person{Rule: Rule{Offer: "ask", Percent: 100, Per: "week", When: "any"}}
	out := []AgentThere{}
	for _, v := range views {
		name := v.Agent
		if v.Looking {
			continue
		}
		g := AgentThere{Agent: name, Out: v.Out || v.Problem != "" || a.against(name) != ""}
		if tier := a.plans[name].Tier; pact.PlanWord.MatchString(tier) {
			g.Plan = tier
		}
		if lends(agentOf(name)) {
			_, why := allowance(anyone, a.settings, a.whoseUsage(name, v.Usage), loans, now)
			g.Out = g.Out || why != ""
		} else {
			g.Out = g.Out || !v.left(now)
		}
		out = append(out, g)
	}
	return out
}

// tellHere says it when something changed, and now and then.
func (l *line) tellHere(agents []AgentThere, now time.Time) error {
	l.Lock()
	old, sum := len(l.last.Computers) == 0, digest(fmt.Appendf(nil, "%v", agents))
	told := l.here == sum && now.Sub(l.hereAt) < time.Hour
	l.Unlock()
	if old || told || l.Machine {
		return nil
	}
	err := l.tell("/line/here", map[string]any{"agents": agents}, nil)
	if err == nil {
		l.Lock()
		l.here, l.hereAt = sum, now
		l.Unlock()
	}
	return err
}
