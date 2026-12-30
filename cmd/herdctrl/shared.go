package main

import (
	"bytes"
	"cmp"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/chacha20poly1305"
	"herdctrl/internal/pact"
)

// What all computers of one person have in common is one note, which the cloud keeps sealed. Each computer writes it from
// the version that it read last, so two that write at once cannot undo each other's change.

const (
	noteFormat = 2 // the newest that this version can read. Up to 1.7.2 it is 1, without Before and Same of a person
	noteTries  = 5
	noteAhead  = 1 << 20             // when the cloud has no note any more, the next one counts from the next multiple of this
	goneFor    = 30 * 24 * time.Hour // an invitation lasts a week
	takenFor   = 35 * 24 * time.Hour // no task is started after that
)

// noting is held by whoever brings the note and my files together.
var noting sync.Mutex

// Note is what makes me the same person on each of my computers, apart from the key.
type Note struct {
	Format  int
	Name    string
	People  []Person
	Peers   map[string]Peer
	Groups  []Group
	Own     []string // see Settings
	Never   []string
	GitHub  Account
	Removed []Gone
	Taken   map[string]time.Time // by the digest of its box, each task that a computer of mine took. By computer, when it last wrote
	Lent    map[string][]Loan    // by computer. Only that computer writes its own
}

// Gone is someone I removed. An invitation that I made before lets them in on none of my computers.
type Gone struct {
	Key    string
	GitHub int64 `json:",omitempty"`
	At     time.Time
}

func (g Gone) is(p Person) bool {
	return g.Key == p.Key || g.GitHub != 0 && g.GitHub == p.GitHub.ID
}

// since says whether I removed this person after they came.
func since(removed []Gone, p Person) bool {
	return slices.ContainsFunc(removed, func(g Gone) bool { return g.is(p) && g.At.After(p.Met) })
}

// Knows is what this computer knows of the note, in shared.json.
type Knows struct {
	Computer string // this one in Lent. It comes from here, so the cloud cannot make two computers one
	Version  int64
	Sum      string   // the digest of the sealed note with that version, or empty when only later ones count
	Session  string   // the digest of the session that read it
	Note     Note     // as it was then
	Again    []string `json:",omitempty"` // whom I have to connect with again, since this computer has another key
	Sent     *Sent    `json:",omitempty"` // the next one, until the cloud says that it has it
}

// Sent is a note that the cloud may have, although no answer said so. Only the very same one is sent again for that version.
// Otherwise the cloud could keep several, and bring back later what I took back in between.
type Sent struct {
	Version int64
	Sealed  []byte
}

// tidy gives the same note the same form everywhere, so that only a change looks like one.
func (n Note) tidy() Note {
	known := func(name string) bool {
		return slices.ContainsFunc(n.People, func(p Person) bool { return p.Name == name })
	}
	var groups []Group
	for _, g := range n.Groups {
		groups = append(groups, Group{g.Name, some(g.People, known), some(g.Places, nil)})
	}
	var people []Person
	for _, p := range n.People {
		p.Rule, p.Places, p.GitHub = p.Rule.filled(), some(p.Places, nil), Account{Login: p.GitHub.Login, ID: p.GitHub.ID}
		if p.Held == p.Key { // We connected again on another computer.
			p.Held = ""
		}
		p.Before = some(p.Before, func(key string) bool { return key != p.Key })
		p.Same = some(p.Same, func(key string) bool {
			return key != p.Key && slices.ContainsFunc(n.People, func(o Person) bool { return o.Key == key })
		})
		people = append(people, p)
	}
	n.People, n.Groups, n.Own, n.GitHub = people, groups, some(n.Own, nil), Account{Login: n.GitHub.Login, ID: n.GitHub.ID}
	// Whoever drops what it does not know would end a hold on all my computers. So a note that has it says so.
	if n.Format = 1; slices.ContainsFunc(n.People, func(p Person) bool { return len(p.Before)+len(p.Same) > 0 }) {
		n.Format = 2
	}
	n.Removed, n.Taken = slices.Clip(n.Removed), maps.Clone(n.Taken)
	n.Peers, n.Lent = maps.Clone(n.Peers), maps.Clone(n.Lent)
	maps.DeleteFunc(n.Lent, func(_ string, loans []Loan) bool { return len(loans) == 0 })
	if n.Peers == nil {
		n.Peers = map[string]Peer{}
	}
	if n.Taken == nil {
		n.Taken = map[string]time.Time{}
	}
	if len(n.Removed) == 0 {
		n.Removed = nil
	}
	if n.Lent == nil {
		n.Lent = map[string][]Loan{}
	}
	if n.Never = some(n.Never, nil); n.Never == nil { // Here an empty list says something: every model is fine.
		n.Never = []string{}
	}
	return n
}

// pruned leaves out what no longer matters.
func (n Note) pruned(now time.Time) Note {
	n = n.tidy()
	n.Removed = slices.DeleteFunc(slices.Clone(n.Removed), func(g Gone) bool { return now.Sub(g.At) > goneFor })
	maps.DeleteFunc(n.Taken, func(_ string, at time.Time) bool { return now.Sub(at) > takenFor })
	return n.tidy()
}

// some are the names of a list that count, each once, or nil when there are none.
func some(list []string, counts func(string) bool) (out []string) {
	for _, x := range list {
		if !slices.Contains(out, x) && (counts == nil || counts(x)) {
			out = append(out, x)
		}
	}
	return out
}

func alike(x, y any) bool {
	one, err1 := json.Marshal(x)
	two, err2 := json.Marshal(y)
	return err1 == nil && err2 == nil && bytes.Equal(one, two)
}

// whole says whether herdctrl can work with a note. My other computers wrote it, but perhaps with another version.
func (n Note) whole() bool {
	names := map[string]bool{}
	for _, p := range n.People {
		if !personName.MatchString(p.Name) || !isKey(p.Key) || p.Held != "" && !isKey(p.Held) || !p.Rule.filled().valid() || names[p.Name] {
			return false
		}
		names[p.Name] = true
	}
	for key, p := range n.Peers {
		if len(p.Public) != publicSize || keyOf(p.Public) != key || slices.ContainsFunc(p.Secrets, func(s []byte) bool { return !isSecret(s) }) {
			return false
		}
	}
	return n.Name == "" || personName.MatchString(n.Name)
}

// settled is the change of the side that made one. When both did, it is the one that allows less.
func settled[T any](base, mine, theirs T, less func(x, y T) bool) T {
	if alike(base, mine) || !alike(base, theirs) && !less(mine, theirs) {
		return theirs
	}
	return mine
}

// sooner is for words that are listed from the one that allows the least.
func sooner(words ...string) func(x, y string) bool {
	return func(x, y string) bool { return slices.Index(words, x) < slices.Index(words, y) }
}

func neither[T any](_, _ T) bool { return false }

// mergeList merges by what names each thing. What is new on either side stays, and what one side removed is gone, whatever
// the other changed about it: someone I no longer work with must not come back by that.
func mergeList[T any](base, mine, theirs []T, id func(T) string, both func(base, mine, theirs T) T) (out []T) {
	find := func(list []T, name string) (found T, ok bool) {
		if i := slices.IndexFunc(list, func(x T) bool { return id(x) == name }); i >= 0 {
			return list[i], true
		}
		return found, false
	}
	for _, t := range theirs {
		b, had := find(base, id(t))
		if m, ok := find(mine, id(t)); ok {
			out = append(out, both(b, m, t))
		} else if !had {
			out = append(out, t)
		}
	}
	for _, m := range mine {
		_, had := find(base, id(m))
		if _, ok := find(theirs, id(m)); !ok && !had {
			out = append(out, m)
		}
	}
	return out
}

func mergeNames(base, mine, theirs []string) []string {
	return mergeList(base, mine, theirs, func(x string) string { return x }, func(_, _, theirs string) string { return theirs })
}

func mergeMap[T any](base, mine, theirs map[string]T, both func(base, mine, theirs T) T) map[string]T {
	names := func(m map[string]T) []string { return slices.Sorted(maps.Keys(m)) }
	out := map[string]T{}
	for _, name := range mergeNames(names(base), names(mine), names(theirs)) {
		m, here := mine[name]
		t, there := theirs[name]
		switch {
		case here && there:
			out[name] = both(base[name], m, t)
		case here:
			out[name] = m
		default:
			out[name] = t
		}
	}
	return out
}

// without leaves out some people, also in the groups.
func (n Note) without(gone func(Person) bool) Note {
	n.People = slices.DeleteFunc(slices.Clone(n.People), gone)
	return n.tidy()
}

// calls gives people other names, also in the groups.
func (n Note) calls(name func(Person) string) Note {
	n, now := n.tidy(), map[string]string{}
	for i, p := range n.People {
		n.People[i].Name = name(p)
		now[p.Name] = n.People[i].Name
	}
	for _, g := range n.Groups {
		for i, member := range g.People {
			g.People[i] = now[member]
		}
	}
	return n
}

// merge brings what I changed since base into theirs. It changes none of the three.
func merge(base, mine, theirs Note) Note {
	base, mine, theirs = base.tidy(), mine.tidy(), theirs.tidy()
	// A person is the same one with a new key, when GitHub says so.
	accounts := map[string]int64{}
	for _, p := range slices.Concat(base.People, mine.People, theirs.People) {
		if p.GitHub.ID != 0 {
			accounts[p.Key] = p.GitHub.ID
		}
	}
	who := func(p Person) string {
		if id := accounts[p.Key]; id != 0 {
			return fmt.Sprint(id)
		}
		return p.Key
	}
	in := func(n Note, p Person) (Person, bool) {
		if i := slices.IndexFunc(n.People, func(o Person) bool { return who(o) == who(p) }); i >= 0 {
			return n.People[i], true
		}
		return Person{}, false
	}
	later := func(_, m, t time.Time) time.Time {
		if m.After(t) {
			return m
		}
		return t
	}
	removed := mergeList(base.Removed, mine.Removed, theirs.Removed, func(g Gone) string { return g.Key }, func(b, m, t Gone) Gone {
		return Gone{t.Key, cmp.Or(t.GitHub, m.GitHub), later(b.At, m.At, t.At)}
	})
	// Whoever one side removed goes first and everywhere, or someone else with that name would get their groups.
	gone := func(p Person) bool {
		_, had := in(base, p)
		_, here := in(mine, p)
		_, there := in(theirs, p)
		return had && !(here && there)
	}
	left := map[string]bool{}
	for _, p := range slices.Concat(base.People, mine.People, theirs.People) {
		left[who(p)] = left[who(p)] || gone(p)
	}
	goes := func(p Person) bool { return left[who(p)] || since(removed, p) }
	base, mine, theirs = base.without(goes), mine.without(goes), theirs.without(goes)
	// They keep the name that they have there. Of two people with one name, the one who is new here gets a number.
	named := func(p Person) string {
		if there, ok := in(theirs, p); ok {
			had, _ := in(base, p)
			here, ok := in(mine, p) // It has the name of the person it took the place of (see samePerson).
			if ok && had.Name == there.Name && !slices.ContainsFunc(theirs.People, func(o Person) bool { return o.Name == here.Name }) {
				return here.Name
			}
			return there.Name
		}
		return freeName(p.Name, slices.Concat(theirs.People, slices.DeleteFunc(slices.Clone(mine.People), func(o Person) bool { return who(o) == who(p) })))
	}
	base, mine, theirs = base.calls(named), mine.calls(named), theirs.calls(named)
	return Note{
		Name: settled(base.Name, mine.Name, theirs.Name, neither),
		GitHub: settled(base.GitHub, mine.GitHub, theirs.GitHub, func(_, y Account) bool {
			return y.ID == 0
		}),
		Own:     mergeNames(base.Own, mine.Own, theirs.Own),
		Never:   mergeNames(base.Never, mine.Never, theirs.Never),
		Removed: removed,
		Taken:   mergeMap(base.Taken, mine.Taken, theirs.Taken, later),
		People: mergeList(base.People, mine.People, theirs.People, who, func(b, m, t Person) Person {
			newer := func(_, _ string) bool { return m.Met.After(t.Met) }
			return Person{
				Name:   t.Name,
				Key:    settled(b.Key, m.Key, t.Key, newer),
				Met:    later(b.Met, m.Met, t.Met),
				Held:   settled(b.Held, m.Held, t.Held, func(_, y string) bool { return y == "" }),
				Before: mergeNames(b.Before, m.Before, t.Before),
				Same:   mergeNames(b.Same, m.Same, t.Same),
				Places: mergeNames(b.Places, m.Places, t.Places),
				GitHub: settled(b.GitHub, m.GitHub, t.GitHub, func(_, y Account) bool { return y.ID == 0 }),
				Rule: Rule{
					Offer:   settled(b.Rule.Offer, m.Rule.Offer, t.Rule.Offer, sooner("never", "ask", "start")),
					Percent: settled(b.Rule.Percent, m.Rule.Percent, t.Rule.Percent, func(x, y float64) bool { return x < y }),
					Per:     settled(b.Rule.Per, m.Rule.Per, t.Rule.Per, sooner("week", "day")),
					When:    settled(b.Rule.When, m.Rule.When, t.Rule.When, sooner("last-day", "weekends", "any")),
					Skip:    settled(b.Rule.Skip, m.Rule.Skip, t.Rule.Skip, func(x, _ bool) bool { return x }),
				},
			}
		}),
		Groups: mergeList(base.Groups, mine.Groups, theirs.Groups, func(g Group) string { return strings.ToLower(g.Name) }, func(b, m, t Group) Group {
			return Group{settled(b.Name, m.Name, t.Name, neither), mergeNames(b.People, m.People, t.People), mergeNames(b.Places, m.Places, t.Places)}
		}),
		Peers: mergeMap(base.Peers, mine.Peers, theirs.Peers, func(b, m, t Peer) Peer {
			if alike(b, m) || alike(b, t) {
				return settled(b, m, t, neither)
			}
			p := Peer{Public: t.Public, Secrets: slices.Clone(t.Secrets)} // Someone may use the one that only this computer agreed on.
			for _, s := range m.Secrets {
				if !slices.ContainsFunc(p.Secrets, func(had []byte) bool { return bytes.Equal(had, s) }) {
					p.Secrets = append(p.Secrets, s)
				}
			}
			p.Secrets = p.Secrets[max(0, len(p.Secrets)-2*mostSecrets):]
			return p
		}),
		Lent: mergeMap(base.Lent, mine.Lent, theirs.Lent, func(b, m, t []Loan) []Loan {
			return settled(b, m, t, func(x, y []Loan) bool { return lentIn(x) > lentIn(y) })
		}),
	}.tidy()
}

func lentIn(loans []Loan) (all float64) {
	for _, l := range loans {
		all += l.Used
	}
	return all
}

// freeName is the name with a number after it, when one of the others has it.
func freeName(name string, others []Person) string {
	taken := func(n string) bool { return slices.ContainsFunc(others, func(p Person) bool { return p.Name == n }) }
	base := strings.TrimRight(name[:min(len(name), 36)], "-")
	for n := 2; taken(name); n++ {
		name = fmt.Sprintf("%s-%d", base, n)
	}
	return name
}

func (me *identity) noteCipher(version int64) (seal, open func([]byte) ([]byte, error), err error) {
	key, err := hkdf.Key(sha256.New, me.seed, nil, "herdctrl shared note", chacha20poly1305.KeySize)
	if err != nil {
		return nil, nil, err
	}
	c, err := chacha20poly1305.New(key)
	about := fmt.Appendf(nil, "herdctrl shared note\n%d", version)
	seal = func(text []byte) ([]byte, error) {
		nonce := make([]byte, c.NonceSize())
		_, _ = rand.Read(nonce)
		return c.Seal(nonce, nonce, text, about), nil
	}
	open = func(sealed []byte) ([]byte, error) {
		if len(sealed) < c.NonceSize() {
			return nil, errNote
		}
		return c.Open(nil, sealed[:c.NonceSize()], sealed[c.NonceSize():], about)
	}
	return seal, open, err
}

func (me *identity) sealNote(n Note, version int64) ([]byte, error) {
	seal, _, err := me.noteCipher(version)
	if err != nil {
		return nil, err
	}
	text, err := json.Marshal(n)
	if err != nil {
		return nil, err
	}
	sealed, err := seal(text)
	if err == nil && len(sealed) > pact.MostNote {
		err = sorry("the list of your people is too long to share with your other computers")
	}
	return sealed, err
}

var (
	errNote  = sorry("the list of your people from your other computers can't be read, so nothing changed here")
	errNewer = sorry("Update herdctrl here. Another computer of yours has a newer version, and until then your people and rules here stay as they are")
	errOld   = sorry("herdctrl.com gave an older list of your people than this computer knows, so nothing changed here")
)

// openNote takes only a note that is newer than the one this computer knows, or that very one.
func (me *identity) openNote(knows Knows, version int64, sealed []byte) (n Note, err error) {
	if version < knows.Version || version == knows.Version && digest(sealed) != knows.Sum {
		return n, errOld
	}
	_, open, err := me.noteCipher(version)
	if err != nil {
		return n, err
	}
	text, err := open(sealed)
	if err != nil {
		return n, errNote
	}
	return readsNote(text)
}

func readsNote(text []byte) (n Note, err error) {
	var is struct{ Format int }
	if json.Unmarshal(text, &is) == nil && is.Format > noteFormat {
		return n, errNewer
	}
	if json.Unmarshal(text, &n) != nil || !n.whole() {
		return Note{}, errNote
	}
	return n.tidy(), nil
}

func (a *app) knows() (s Knows, err error) {
	err = a.read(sharedFile, &s)
	s.Computer, s.Note = cmp.Or(s.Computer, random()), s.Note.tidy()
	return s, err
}

// into puts the part of the note that my settings hold into them. note is the way back.
func (n Note) into(s *Settings) {
	s.Name, s.Groups, s.Own, s.Never = cmp.Or(n.Name, s.Name), n.Groups, n.Own, n.Never
}

// note is the shared note as my files have it now. What this computer lent leaves out weeks that are over.
func (a *app) note(knows Knows, now time.Time) (Note, error) {
	loans, err := readAll[Loan](a, loansDir)
	if err != nil {
		return Note{}, err
	}
	loans = slices.DeleteFunc(loans, func(l Loan) bool { return !l.Resets.After(now) || l.Used == 0 })
	taken, err := a.took()
	if err != nil {
		return Note{}, err
	}
	n := Note{Name: a.settings.Name, People: a.people, Peers: a.peers, Groups: a.settings.Groups, Own: a.settings.Own, Never: a.settings.Never,
		GitHub: a.github, Removed: a.removed, Taken: taken, Lent: maps.Clone(knows.Note.Lent)}
	for box, at := range knows.Note.Taken {
		if at.After(n.Taken[box]) {
			n.Taken[box] = at
		}
	}
	if n.Lent == nil {
		n.Lent = map[string][]Loan{}
	}
	n.Lent[knows.Computer] = loans
	if n.GitHub.ID == 0 { // I signed out on this computer, and not on the others.
		n.GitHub = knows.Note.GitHub
	}
	return n.pruned(now), nil
}

// took says when this computer took each task, by the digest of its box.
func (a *app) took() (map[string]time.Time, error) {
	out := map[string]time.Time{}
	files, _ := os.ReadDir(filepath.Join(a.home, takenDir))
	for _, f := range files {
		if box, ok := strings.CutSuffix(f.Name(), ".json"); ok {
			var t Taken
			if err := a.read(filepath.Join(takenDir, f.Name()), &t); err != nil {
				return nil, err
			}
			out[box] = t.At.UTC()
		}
	}
	return out, nil
}

// takeNote puts a note into my files. Whoever calls it holds the lock of change.
func (a *app) takeNote(n Note) error {
	for _, p := range n.People {
		for _, had := range a.people {
			if had.Key != p.Key && (had.GitHub.ID != 0 && had.GitHub.ID == p.GitHub.ID || slices.Contains(p.Before, had.Key)) {
				if err := a.moveLoans(had.Key, p.Key); err != nil {
					return err
				}
			}
		}
	}
	a.people, a.peers, a.removed = n.People, n.Peers, n.Removed
	n.into(&a.settings)
	return errors.Join(a.write(removedFile, a.removed), a.write(peersFile, a.peers), a.savePeople(), a.saveSettings())
}

// shares says whether this computer knows a shared note.
func (a *app) shares() bool {
	knows, err := a.knows()
	return err != nil || knows.Version > 0
}

// syncNote brings the shared note and my files together, and says whether my files changed. A cloud that keeps no notes is
// never asked for one.
func (a *app) syncNote(l *line, now time.Time) (news bool, err error) {
	has := l.heard()
	if len(has.Computers) == 0 || l.Machine {
		return false, nil
	}
	noting.Lock()
	defer noting.Unlock()
	for try := 0; ; try++ {
		theirs, sealed := has.Note, []byte(nil)
		knows, err := a.knows()
		if err != nil {
			return news, err
		}
		if try > 0 || theirs != knows.Version || knows.Session != digest([]byte(l.Session)) {
			if theirs, sealed, err = l.readNote(); err != nil {
				return news, err
			}
		}
		changed, write, err := a.mergeNote(l, knows, theirs, sealed, now)
		if news = news || changed; !write || err != nil {
			return news, err
		}
		again, err := a.writeNote(l, now)
		if again = again || refusedAs(err, pact.Changed); !again || try == noteTries {
			return news, err
		}
	}
}

func (l *line) readNote() (version int64, sealed []byte, err error) {
	var got struct {
		Version int64
		Sealed  []byte
	}
	answer, err := l.ask("GET", "/line/note", nil, 2*pact.MostNote, remoteLimit, lineLimit)
	if err == nil {
		err = understand(answer, &got)
	}
	if err == nil && (got.Version < 0 || got.Version > 0 && len(got.Sealed) == 0) {
		err = errNote
	}
	return got.Version, got.Sealed, err
}

// mergeNote takes in the note that was read, if one was. It says whether that changed my files, and whether they now hold
// something that the cloud has yet to get.
func (a *app) mergeNote(l *line, knows Knows, version int64, sealed []byte, now time.Time) (news, write bool, err error) {
	done, err := a.change()
	if err != nil {
		return false, false, err
	}
	defer done()
	theirs, session := knows.Note, digest([]byte(l.Session))
	if sealed != nil || version != knows.Version {
		got, bad := Note{}, errOld
		if sealed != nil {
			got, bad = a.me.openNote(knows, version, sealed)
		} else if version == 0 && knows.Version == 0 {
			bad = nil
		}
		if bad == nil {
			theirs = got.tidy()
			if knows, err = a.arrived(knows, version, theirs); err != nil {
				return false, false, err
			}
		} else if version == 0 && (knows.Session != session || knows.Sum == "") { // I deleted my account there and came back.
			// Or it only says so. The count goes on above every note that it may still have, also of my other computers.
			if knows.Sum != "" {
				knows.Version, knows.Sum, knows.Sent = (knows.Version/noteAhead+1)*noteAhead, "", nil
			}
			return false, true, a.write(sharedFile, knows)
		} else {
			return false, false, bad
		}
	}
	mine, err := a.note(knows, now)
	if err != nil {
		return false, false, err
	}
	merged := merge(knows.Note, mine, theirs).pruned(now)
	if !alike(merged, mine) {
		if err := a.takeNote(merged); err != nil {
			return false, false, err
		}
		news = true
	}
	next := Knows{knows.Computer, version, knows.Sum, session, theirs, a.stillAgain(knows.Again), knows.Sent}
	if sealed != nil {
		next.Sum = digest(sealed)
	}
	if !alike(next, knows) {
		if err := a.write(sharedFile, next); err != nil {
			return news, false, err
		}
	}
	return news, version == 0 || !alike(merged, theirs), nil
}

// arrived says what this computer knows when it reads a note that holds the last one it sent, perhaps with a change of
// another computer on top. What I changed since then counts from there.
func (a *app) arrived(knows Knows, version int64, theirs Note) (Knows, error) {
	s := knows.Sent
	if s == nil {
		return knows, nil
	}
	if s.Version <= version { // It arrived by now, or never will.
		knows.Sent = nil
	}
	if s.Version <= knows.Version {
		return knows, nil
	}
	sent, err := a.me.openNote(Knows{}, s.Version, s.Sealed)
	if err == nil && !theirs.Taken[knows.Computer].Before(sent.Taken[knows.Computer]) {
		knows.Note = sent
	}
	return knows, err
}

// writeNote makes the next version from my files. When an earlier one had no answer, it sends that one, and says that my
// files may hold more.
func (a *app) writeNote(l *line, now time.Time) (more bool, err error) {
	knows, err := a.knows()
	if err != nil {
		return false, err
	}
	next := knows.Version + 1
	if more = knows.Sent != nil && knows.Sent.Version == next; !more {
		mine, err := a.note(knows, now)
		if err != nil {
			return false, err
		}
		at := now.UTC()
		if last := mine.Taken[knows.Computer]; !at.After(last) { // The clock went back.
			at = last.Add(1)
		}
		mine.Taken[knows.Computer] = at
		sealed, err := a.me.sealNote(mine, next)
		if err != nil {
			return false, err
		}
		knows.Sent = &Sent{next, sealed}
		if err := a.write(sharedFile, knows); err != nil {
			return false, err
		}
	}
	var made struct{ Version int64 }
	if err := l.tell("/line/note", map[string]any{"version": knows.Version, "sealed": knows.Sent.Sealed}, &made); err != nil {
		return false, err
	}
	if made.Version != next {
		return false, errNote
	}
	mine, err := a.me.openNote(Knows{}, next, knows.Sent.Sealed)
	if err != nil {
		return false, err
	}
	return more, a.write(sharedFile, Knows{knows.Computer, next, digest(knows.Sent.Sealed), digest([]byte(l.Session)), mine, knows.Again, nil})
}
