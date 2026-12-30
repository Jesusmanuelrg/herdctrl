package main

import (
	"errors"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"
)

func seedOf(n byte) []byte { return slices.Repeat([]byte{n}, seedSize) }

func somebody(name string, n byte) Person {
	raw := slices.Repeat([]byte{n}, 32)
	return Person{Name: name, Key: keyOf(raw), Rule: Rule{}.filled(), Places: []string{acme}}
}

func noteOf(people ...Person) Note {
	return Note{Name: "ana", People: people, Groups: []Group{{Name: "Studio", People: []string{"jan"}}}, Never: []string{"fable"}}.tidy()
}

func namesOf(n Note) (out []string) {
	for _, p := range n.People {
		out = append(out, p.Name)
	}
	return out
}

func TestMergeKeepsWhatEachComputerChanged(t *testing.T) {
	t.Parallel()
	jan, eve, bob := somebody("jan", 1), somebody("eve", 2), somebody("bob", 3)
	base := noteOf(jan, eve)
	with := func(change func(n *Note)) Note {
		n := base.tidy()
		change(&n)
		return n.tidy()
	}

	theirs := with(func(n *Note) { n.People[0].Rule.Percent, n.Name, n.Never = 5, "anna", nil })
	if got := merge(base, base, theirs); !alike(got, theirs) {
		t.Errorf("I changed nothing, and got %+v", got)
	}
	mine := with(func(n *Note) { n.People[0].Rule.Offer, n.People[1].Rule.Percent = "start", 40 })
	if got := merge(base, mine, base); !alike(got, mine) {
		t.Errorf("only I changed something, and got %+v", got)
	}
	got := merge(base, mine, theirs)
	if r := got.People[0].Rule; r.Offer != "start" || r.Percent != 5 || got.People[1].Rule.Percent != 40 || got.Name != "anna" || len(got.Never) != 0 {
		t.Errorf("both changed other things: %+v", got)
	}

	// When both changed the same thing, what allows less wins on either side.
	less, more := Rule{"never", 3, "week", "last-day", true}, Rule{"start", 40, "week", "weekends", false}
	odd := base.tidy()
	odd.People[0].Rule = Rule{"ask", 20, "", "any", false}.filled()
	of := func(r Rule) Note { n := odd.tidy(); n.People[0].Rule = r; return n.tidy() }
	for _, got := range []Note{merge(odd, of(less), of(more)), merge(odd, of(more), of(less))} {
		if got.People[0].Rule != less {
			t.Errorf("%+v", got.People[0].Rule)
		}
	}

	added := merge(base, with(func(n *Note) {
		n.People = append(n.People, bob)
		n.Groups[0].People = append(n.Groups[0].People, "bob")
	}),
		with(func(n *Note) {
			n.People = append(n.People, somebody("zoe", 4))
			n.Groups[0].People = append(n.Groups[0].People, "eve")
			n.Groups = append(n.Groups, Group{Name: "Home"})
		}))
	if names := namesOf(added); !slices.Equal(names, []string{"jan", "eve", "zoe", "bob"}) || !slices.Equal(added.Groups[0].People, []string{"jan", "eve", "bob"}) || len(added.Groups) != 2 {
		t.Errorf("%v %+v", names, added.Groups)
	}
	without := with(func(n *Note) { n.People = n.People[1:] })
	for _, got := range []Note{merge(base, without, theirs), merge(base, mine, without)} {
		if names := namesOf(got); !slices.Equal(names, []string{"eve"}) || len(got.Groups[0].People) != 0 {
			t.Errorf("someone who was removed is back: %v %+v", names, got.Groups)
		}
	}

	// Two new people with one name stay two, also in the group.
	other := somebody("bob", 5)
	two := merge(base, with(func(n *Note) { n.People = append(n.People, bob); n.Groups[0].People = []string{"bob"} }), with(func(n *Note) { n.People = append(n.People, other) }))
	if names := namesOf(two); !slices.Equal(names, []string{"jan", "eve", "bob", "bob-2"}) || two.People[2].Key != other.Key || !slices.Equal(two.Groups[0].People, []string{"bob-2"}) {
		t.Errorf("%v %+v", names, two.Groups)
	}

	// Someone who was removed and comes back with another key keeps the name.
	again := merge(base, with(func(n *Note) { n.People = []Person{n.People[1], other}; n.People[1].Name = "jan" }), base)
	if names := namesOf(again); !slices.Equal(names, []string{"eve", "jan"}) {
		t.Errorf("%v", names)
	}

	// A new computer of jan on one side, and a new rule for him on the other.
	base.People[0].GitHub = Account{Login: "jan", ID: 7}
	moved := with(func(n *Note) { n.People[0].Key = bob.Key })
	ruled := with(func(n *Note) { n.People[0].Rule.Percent = 33 })
	for _, got := range []Note{merge(base, moved, ruled), merge(base, ruled, moved)} {
		if len(got.People) != 2 || got.People[0].Key != bob.Key || got.People[0].Rule.Percent != 33 {
			t.Errorf("%+v", got.People)
		}
	}

	// Each computer writes only what it lent itself.
	until := time.Now().Add(time.Hour).UTC()
	one, other2 := []Loan{{Task: "1", Agent: "claude", Resets: until, Used: 1}}, []Loan{{Task: "2", Agent: "claude", Resets: until, Used: 2}}
	lent := merge(base, with(func(n *Note) { n.Lent["a"] = one }), with(func(n *Note) { n.Lent["b"] = other2 }))
	if !alike(lent.Lent, map[string][]Loan{"a": one, "b": other2}) {
		t.Errorf("%+v", lent.Lent)
	}
}

// Whatever two computers do, they end with the same note, and merging changes nothing that it was given.
// A person with a new key and no account is known by the key alone, so the note must say that they took a place.
func TestAPersonOnANewComputerKeepsTheirNameEverywhere(t *testing.T) {
	t.Parallel()
	old, now := somebody("jan", 1), somebody("jan-2", 2)
	old.Same = []string{now.Key}
	base := noteOf(old, now)
	if !alike(base.People[0].Same, old.Same) {
		t.Fatalf("%+v", base.People)
	}
	// Version 1.7.1 reads format 1. It would write the note back without these, as if I had answered.
	replaced := now
	replaced.Before = []string{old.Key}
	if base.Format != 2 || noteOf(replaced).Format != 2 || noteOf(now).Format != 1 {
		t.Errorf("formats %d, %d and %d", base.Format, noteOf(replaced).Format, noteOf(now).Format)
	}
	is := now
	is.Name, is.Before, is.Rule.Percent = "jan", []string{old.Key}, 40
	mine := noteOf(is)
	for _, theirs := range []Note{base, noteOf(old, now, somebody("eve", 3))} {
		got := merge(base, mine, theirs)
		if p := got.People[0]; p.Name != "jan" || p.Key != now.Key || p.Rule.Percent != 40 || !slices.Equal(p.Before, is.Before) || !slices.Equal(got.Groups[0].People, []string{"jan"}) || len(got.People) != len(theirs.People)-1 {
			t.Errorf("%+v %+v", got.People, got.Groups)
		}
	}
	if got := merge(base, base, mine); got.People[0].Name != "jan" || len(got.People) != 1 {
		t.Errorf("%+v", got.People)
	}
}

func TestTwoComputersAgreeInTheEnd(t *testing.T) {
	t.Parallel()
	from := rand.New(rand.NewPCG(1, 2))
	change := func(n Note) Note {
		n = n.tidy()
		n.People = slices.Clone(n.People)
		switch i := from.IntN(len(n.People) + 1); from.IntN(5) {
		case 0:
			n.People = append(n.People, somebody(freeName("new", n.People), byte(from.IntN(200)+20)))
		case 1:
			if i < len(n.People) {
				n.People = slices.Delete(n.People, i, i+1)
			}
		case 2:
			if i < len(n.People) {
				n.People[i].Rule.Percent = float64(from.IntN(100) + 1)
			}
		case 3:
			n.Groups = append(slices.Clone(n.Groups), Group{Name: string(rune('a' + from.IntN(26)))})
			if slices.ContainsFunc(n.Groups[:len(n.Groups)-1], func(g Group) bool { return g.Name == n.Groups[len(n.Groups)-1].Name }) {
				n.Groups = n.Groups[:len(n.Groups)-1]
			}
		case 4:
			n.Own = append(slices.Clone(n.Own), string(rune('a'+from.IntN(26))))
		}
		keys := map[string]bool{}
		n.People = slices.DeleteFunc(n.People, func(p Person) bool { had := keys[p.Key]; keys[p.Key] = true; return had })
		return n.tidy()
	}
	for range 500 {
		base := change(change(noteOf(somebody("jan", 1), somebody("eve", 2))))
		a, b := change(change(base)), change(change(base))
		first := merge(base, a, base) // a writes first,
		if !alike(first, a) {
			t.Fatalf("a wrote %+v\nand has %+v", first, a)
		}
		second := merge(base, b, first) // b after it,
		a = change(a)                   // and a reads that after one more change.
		third := merge(first, a, second)
		if got := merge(second, second, third); !alike(got, third) || !third.whole() || !second.whole() {
			t.Fatalf("a has %+v\nb has %+v", third, got)
		}
		was := []Note{base.tidy(), a.tidy(), b.tidy()}
		if _ = merge(base, a, b); !reflect.DeepEqual(was, []Note{base, a, b}) {
			t.Fatal("merging changed what it was given")
		}
	}
}

func TestOnlyANewerNoteCounts(t *testing.T) {
	t.Parallel()
	me, _ := identityOf(seedOf(1))
	eve, _ := identityOf(seedOf(2))
	n := noteOf(somebody("jan", 1))
	seal := func(who *identity, version int64) []byte {
		sealed, err := who.sealNote(n, version)
		if err != nil {
			t.Fatal(err)
		}
		return sealed
	}
	five := seal(me, 5)
	knows := Knows{Version: 5, Sum: digest(five)}
	bent := slices.Clone(five)
	bent[20] ^= 1
	for what, c := range map[string]struct {
		knows   Knows
		version int64
		sealed  []byte
		want    error
	}{
		"the same":                  {knows, 5, five, nil},
		"the next":                  {knows, 6, seal(me, 6), nil},
		"an older one":              {knows, 4, seal(me, 4), errOld},
		"other bytes":               {knows, 5, seal(me, 5), errOld},
		"an old one as a new one":   {knows, 6, five, errNote},
		"one that was changed":      {Knows{}, 5, bent, errNote},
		"one of someone else":       {knows, 6, seal(eve, 6), errNote},
		"nothing":                   {knows, 6, nil, errNote},
		"one that is far too short": {knows, 6, []byte("short"), errNote},
	} {
		got, err := me.openNote(c.knows, c.version, c.sealed)
		if !errors.Is(err, c.want) || err == nil && !alike(got, n) {
			t.Errorf("%s: %v %+v", what, err, got)
		}
	}
}

// Each of these is something that a removed person, an old copy or a computer with old news could bring back.
func TestWhatMergingNeverBringsBack(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC().Round(time.Second)
	jan, eve := somebody("jan", 1), somebody("eve", 2)
	base := noteOf(jan, eve)
	with := func(change func(n *Note)) Note {
		n := base.tidy()
		change(&n)
		return n.tidy()
	}
	gone := func(n *Note) {
		n.People = n.People[1:]
		n.Removed = append(n.Removed, Gone{Key: jan.Key, At: now})
	}
	edited := with(func(n *Note) {
		n.People[0].Rule, n.People[0].Places = Rule{"start", 90, "day", "any", false}, []string{acme, "github.com/more"}
	})
	for what, got := range map[string]Note{
		"removed there, changed here":                       merge(base, edited, with(gone)),
		"removed here, changed there":                       merge(base, with(gone), edited),
		"removed there, let in here by an older invitation": merge(noteOf(eve), with(func(n *Note) { n.People[0].Met = now.Add(-time.Hour) }), with(gone)),
		"removed there, and this one has no note yet":       merge(Note{}, base, with(gone)),
	} {
		if names := namesOf(got); !slices.Equal(names, []string{"eve"}) || len(got.Removed) != 1 || len(got.Groups[0].People) != 0 {
			t.Errorf("%s: %v %+v", what, names, got)
		}
	}
	if got := merge(with(gone), with(func(n *Note) { gone(n); jan.Met = now.Add(time.Minute); n.People = append(n.People, jan) }), with(gone)); len(got.People) != 2 {
		t.Errorf("a new invitation is no good: %+v", got.People)
	}
	if left := with(gone).pruned(now.Add(goneFor + time.Hour)); left.Removed != nil {
		t.Errorf("%+v", left.Removed)
	}

	// Someone with the name of who was removed does not get their groups.
	other := somebody("jan", 9)
	if got := merge(base, base, with(func(n *Note) { gone(n); n.Groups[0].People = nil; n.People = append(n.People, other) })); len(got.Groups[0].People) != 0 || len(got.People) != 2 {
		t.Errorf("%+v %+v", got.Groups, namesOf(got))
	}

	// What was agreed on two computers at once is good on both.
	public, s1, s2, s3 := make([]byte, publicSize), newSecret(), newSecret(), newSecret()
	knows := func(secrets ...[]byte) Note {
		return with(func(n *Note) { n.Peers = map[string]Peer{keyOf(public): {public, secrets}} })
	}
	if got := merge(knows(s1), knows(s1, s2), knows(s1, s3)).Peers[keyOf(public)].Secrets; len(got) != 3 {
		t.Errorf("%d secrets", len(got))
	}

	// Taken tasks add up, and are kept for longer than anyone could start one of them.
	took := merge(base, with(func(n *Note) { n.Taken["a"] = now }), with(func(n *Note) { n.Taken["b"] = now }))
	if len(took.Taken) != 2 || len(took.pruned(now.Add(34*24*time.Hour)).Taken) != 2 || len(took.pruned(now.Add(36*24*time.Hour)).Taken) != 0 {
		t.Errorf("%+v", took.Taken)
	}
}

// twoMacs are the two computers of ana. She works with jan, and no app runs.
func twoMacs(t *testing.T) (one, other *mac, w *wire) {
	t.Helper()
	ps, w := withComputers(t, "ana", "jan", "other")
	w.set(func() { w.computers["other"] = &computer{login: "ana", id: "a9", name: "Mac"} })
	if err := os.MkdirAll(filepath.Join(ps[2].dir, "herdctrl"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ps[2].dir, "herdctrl", keyFile), []byte(readFile(t, filepath.Join(ps[0].dir, "herdctrl", keyFile))), 0o600); err != nil {
		t.Fatal(err)
	}
	ps[2].wire = w
	ps[2].computer("other")
	one, other = &mac{ps[0]}, &mac{ps[2]}
	one.syncs(nil)
	other.syncs(nil)
	return one, other, w
}

type mac struct{ *person }

// syncs does what each look does with the note.
func (m *mac) syncs(want error) {
	m.t.Helper()
	a := m.loaded()
	l, err := a.line()
	if err == nil {
		_, err = l.list("")
	}
	if err == nil {
		_, err = a.syncNote(l, time.Now())
	}
	if !errors.Is(err, want) {
		m.t.Fatalf("%s: %v, and not %v", m.name, err, want)
	}
}

// works is where ana works with jan.
func (m *mac) works(places ...string) {
	m.t.Helper()
	a := m.loaded()
	a.do(m.t, func() error { a.people[0].Places = places; return a.savePeople() })
}

func (m *mac) worksIn(places ...string) {
	m.t.Helper()
	if got := m.loaded().people[0].Places; !slices.Equal(slices.Sorted(slices.Values(got)), places) {
		m.t.Errorf("%s works with jan in %v, and not in %v", m.name, got, places)
	}
}

func TestANoteWhoseAnswerIsLost(t *testing.T) {
	t.Parallel()
	const more, there = "github.com/more", "github.com/there"
	// lost is what ana sent without an answer: that she works with jan in more, too.
	lost := func(t *testing.T) (one, other *mac, w *wire, kept []*wireNote) {
		one, other, w = twoMacs(t)
		w.set(func() { w.keeps = &kept })
		one.works(acme, more)
		one.syncs(errAway)
		return one, other, w, kept
	}
	serves := func(w *wire, n *wireNote) { w.set(func() { w.notes["ana"], w.keeps = n, nil }) }

	t.Run("and the cloud brings it back later", func(t *testing.T) {
		t.Parallel()
		one, _, w, kept := lost(t)
		w.set(func() { w.keeps = &kept })
		one.works(acme)
		one.syncs(nil) // It has nothing to say, or says it again.
		one.works(acme, there)
		one.syncs(errAway)
		one.works(acme)
		for _, n := range kept {
			if !slices.Equal(n.sealed, kept[0].sealed) {
				t.Error("the cloud has two notes for one version")
			}
		}
		serves(w, kept[len(kept)-1])
		one.syncs(nil)
		one.worksIn(acme)
	})
	t.Run("and another computer goes on from it", func(t *testing.T) {
		t.Parallel()
		one, other, w, kept := lost(t)
		serves(w, kept[0])
		other.syncs(nil)
		other.worksIn(acme, more)
		other.works(more, there)
		other.syncs(nil)
		one.works(acme)
		one.syncs(nil)
		one.worksIn(there)
		other.syncs(nil)
		other.worksIn(there)
	})
	t.Run("and this computer comes back after another one went on from it", func(t *testing.T) {
		t.Parallel()
		one, other, w, kept := lost(t)
		serves(w, kept[0])
		other.syncs(nil)
		other.works(acme, more, there)
		other.syncs(nil)
		one.works(acme)
		a := one.loaded()
		c, err1 := a.cloud()
		is, err2 := other.loaded().knows()
		if err := errors.Join(err1, err2, a.comesBack(c, handed{Note: is.Note, Version: is.Version, Sum: is.Sum})); err != nil {
			t.Fatal(err)
		}
		one.worksIn(acme, there)
		one.syncs(nil)
		other.syncs(nil)
		other.worksIn(acme, there)
	})
	t.Run("and it never arrived", func(t *testing.T) {
		t.Parallel()
		one, other, w, _ := lost(t)
		w.set(func() { w.keeps = nil })
		for _, place := range []string{there, "github.com/twice"} {
			other.works(append(slices.Clone(other.loaded().people[0].Places), place)...)
			other.syncs(nil)
		}
		one.syncs(nil)
		one.worksIn(acme, more, there, "github.com/twice")
		other.syncs(nil)
		other.worksIn(acme, more, there, "github.com/twice")
	})
	t.Run("and it goes again", func(t *testing.T) {
		t.Parallel()
		one, other, w, _ := lost(t)
		w.set(func() { w.keeps = nil })
		one.works(acme, there)
		one.syncs(nil)
		other.syncs(nil)
		other.worksIn(acme, there)
	})
}

// The cloud can always say that I deleted my account there, and it may still have every note.
func TestACloudThatForgotTheNote(t *testing.T) {
	t.Parallel()
	const more = "github.com/more"
	one, other, w := twoMacs(t)
	links := func(m *mac, session string) {
		w.set(func() { w.computers[session] = &computer{login: "ana", id: "a-" + session, name: "Mac"} })
		m.computer(session)
	}
	has := func() (n wireNote) { w.set(func() { n = *w.notes["ana"] }); return n }
	one.works(acme, more)
	one.syncs(nil)
	old := has()
	one.works(acme)
	one.syncs(nil)
	other.syncs(nil)

	var kept []*wireNote
	w.set(func() { w.notes["ana"], w.keeps = nil, &kept })
	links(one, "again")
	one.syncs(errAway) // The first one after it can get lost, too.
	w.set(func() { w.notes["ana"], w.keeps = &old, nil })
	one.syncs(errOld)
	w.set(func() { w.notes["ana"] = nil })
	one.syncs(nil)
	now := has()
	w.set(func() { w.notes["ana"] = &old })
	one.syncs(errOld)
	one.worksIn(acme)

	// My other computer needs nothing new for it.
	w.set(func() { w.notes["ana"] = &now })
	one.works(acme, "github.com/there")
	one.syncs(nil)
	links(other, "other again")
	other.syncs(nil)
	other.worksIn(acme, "github.com/there")
}
