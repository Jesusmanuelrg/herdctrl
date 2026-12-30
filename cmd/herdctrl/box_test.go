package main

import (
	"bytes"
	"crypto/rand"
	"path/filepath"
	"slices"
	"testing"

	"herdctrl/internal/sntrup761"
)

func someone(t *testing.T) *identity {
	t.Helper()
	seed := make([]byte, seedSize)
	_, _ = rand.Read(seed)
	me, err := identityOf(seed)
	if err != nil {
		t.Fatal(err)
	}
	return me
}

func TestABoxOpensOnlyForItsTwoPeople(t *testing.T) {
	t.Parallel()
	ana, jan, eve := someone(t), someone(t), someone(t)
	secret, other := bytes.Repeat([]byte{1}, 64), bytes.Repeat([]byte{2}, 64)
	text := []byte("the whole task")
	raw, err := ana.seal(text, jan.public, secret)
	if err != nil {
		t.Fatal(err)
	}
	changed := func(at int) []byte { b := bytes.Clone(raw); b[at] ^= 1; return b }
	for _, c := range []struct {
		why  string
		who  *identity
		raw  []byte
		from *identity
		mine bool
		with [][]byte
		want bool
	}{
		{"jan", jan, raw, ana, false, [][]byte{secret}, true},
		{"jan, who also has another secret", jan, raw, ana, false, [][]byte{secret, other}, true},
		{"ana, who made it", ana, raw, jan, true, [][]byte{secret}, true},
		{"jan without the secret they agreed on", jan, raw, ana, false, [][]byte{other}, false},
		{"jan, as if he had made it", jan, raw, ana, true, [][]byte{secret}, false},
		{"jan, as if it came from eve", jan, raw, eve, false, [][]byte{secret}, false},
		{"eve", eve, raw, ana, false, [][]byte{secret}, false},
		{"another nonce", jan, changed(0), ana, false, [][]byte{secret}, false},
		{"another sntrup761 part", jan, changed(40), ana, false, [][]byte{secret}, false},
		{"another end of the sntrup761 part", ana, changed(boxStart - 1), jan, true, [][]byte{secret}, false},
		{"another text", jan, changed(len(raw) - 1), ana, false, [][]byte{secret}, false},
		{"too short", jan, raw[:boxStart+3], ana, false, [][]byte{secret}, false},
		{"empty", jan, nil, ana, false, [][]byte{secret}, false},
	} {
		got, ok := c.who.open(c.raw, Peer{c.from.public, c.with}, c.mine)
		if ok != c.want || ok && !bytes.Equal(got, text) {
			t.Errorf("%s: opened %v %q", c.why, ok, got)
		}
	}
	if bytes.Contains(raw, text) {
		t.Error("the text is readable")
	}
	if again, _ := ana.seal(text, jan.public, secret); bytes.Equal(again[:boxStart], raw[:boxStart]) {
		t.Error("two boxes start the same")
	}
}

// Someone who broke X25519 holds both of its private keys, and here also knows the secret from the invitation.
func TestBreakingX25519AloneOpensNothing(t *testing.T) {
	t.Parallel()
	ana, jan, eve := someone(t), someone(t), someone(t)
	secret := bytes.Repeat([]byte{1}, 64)
	raw, err := ana.seal([]byte("x"), jan.public, secret)
	if err != nil {
		t.Fatal(err)
	}
	broken := &identity{seed: jan.seed, curve: jan.curve, lattice: eve.lattice, public: jan.public}
	if _, ok := broken.open(raw, Peer{ana.public, [][]byte{secret}}, false); ok {
		t.Error("opened without the sntrup761 key")
	}
	// And the other way round, for whoever broke sntrup761.
	broken = &identity{seed: jan.seed, curve: eve.curve, lattice: jan.lattice, public: jan.public}
	if _, ok := broken.open(raw, Peer{ana.public, [][]byte{secret}}, false); ok {
		t.Error("opened without the X25519 key")
	}
}

func TestOnlyWholeSafeKeysAreKept(t *testing.T) {
	t.Parallel()
	a := &app{home: t.TempDir(), me: someone(t), peers: map[string]Peer{}}
	good, secret := someone(t).public, newSecret()
	weak := slices.Concat(make([]byte, 32), good[32:]) // With this one, X25519 always gives 0.
	for why, c := range map[string]struct{ named, public, secret []byte }{
		"another key": {someone(t).public, good, secret}, "cut": {good[:sntrup761.PublicKeySize], good[:sntrup761.PublicKeySize], secret},
		"weak": {weak, weak, secret}, "no secret": {good, good, nil},
		"a secret that someone chose": {good, good, bytes.Repeat([]byte{1}, 64)},
	} {
		if err := a.meet(keyOf(c.named), c.public, c.secret); err == nil {
			t.Errorf("kept %s", why)
		}
	}
	if err := a.meet(keyOf(good), good, secret); err != nil {
		t.Error(err)
	}
}

// Two people can accept each other's invitations at once. Then a task can arrive just before the secret that opens it.
func TestATaskThatCameBeforeItsSecretIsFoundLater(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	ps := people(t, "ana", "jan")
	ana, jan := ps[0], ps[1]
	t.Setenv("HERDCTRL_HOME", filepath.Join(jan.dir, "herdctrl"))
	a, j := ana.loaded(), jan.loaded()
	if err := a.meet(j.key, j.me.public, newSecret()); err != nil {
		t.Fatal(err)
	}
	sent(t, ana.herdctrl("pass", "jan", "--yes"))
	waiting := func() int {
		t.Helper()
		j = jan.loaded()
		r, err := j.checkout(jan.checkout)
		if err != nil {
			t.Fatal(err)
		}
		heads, err := r.boxes(0)
		if err != nil {
			t.Fatal(err)
		}
		found, err := j.parcels(r.project().key(), []cargo{{by: r, versions: heads}}, false)
		if err != nil {
			t.Fatal(err)
		}
		return len(found)
	}
	if n := waiting(); n != 0 {
		t.Fatalf("%d tasks opened without the secret", n)
	}
	secrets := ana.loaded().peers[j.key].Secrets
	if err := j.meet(a.key, a.me.public, secrets[len(secrets)-1]); err != nil {
		t.Fatal(err)
	}
	if n := waiting(); n != 1 {
		t.Errorf("%d tasks after the secret came", n)
	}
}
