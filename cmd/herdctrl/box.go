package main

import (
	"bytes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha3"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"io"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/chacha20poly1305"

	"herdctrl/internal/sntrup761"
)

// A box takes three secrets to open: one from X25519, one from sntrup761, which is made to stand against quantum
// computers, and one that the two people agreed on when they connected. Whoever breaks one of them still has
// nothing, and without the third nobody can make a box in someone's name.

const (
	seedSize    = 32 // the key file
	mostSecrets = 4  // with one person
	publicSize  = 32 + sntrup761.PublicKeySize
	boxStart    = 32 + sntrup761.CiphertextSize // the nonce, then what gives the sntrup761 secret
)

// identity is both of my key pairs, made from the 32 bytes in my key file.
type identity struct {
	seed    []byte
	curve   *ecdh.PrivateKey
	lattice []byte
	public  []byte // of the curve, then of the lattice
	last    atomic.Pointer[opening]
}

// opening remembers the last box, because it is tried with each of my people.
type opening struct{ ciphertext, lattice []byte }

func (me *identity) decapsulate(ciphertext []byte) []byte {
	if had := me.last.Load(); had != nil && bytes.Equal(had.ciphertext, ciphertext) {
		return had.lattice
	}
	lattice := sntrup761.Decapsulate(ciphertext, me.lattice)
	me.last.Store(&opening{bytes.Clone(ciphertext), lattice})
	return lattice
}

// Peer is what I need to seal for someone. Secrets are the ones we agreed on, the newest last. Each is 32 random bytes
// and their SHA-256. No file holds that by chance, so nobody can keep a file of mine from being sent by choosing a secret
// that is in it.
type Peer struct {
	Public  []byte
	Secrets [][]byte
}

var identities sync.Map // by seed, because making one takes some milliseconds

func identityOf(seed []byte) (*identity, error) {
	if made, ok := identities.Load(string(seed)); ok {
		return made.(*identity), nil
	}
	if len(seed) != seedSize {
		return nil, sorry("this key is damaged")
	}
	me := &identity{seed: seed}
	raw := make([]byte, 32)
	_, err := io.ReadFull(me.stream("curve"), raw)
	if err == nil {
		me.curve, err = ecdh.X25519().NewPrivateKey(raw)
	}
	var public []byte
	if err == nil {
		public, me.lattice, err = sntrup761.GenerateKey(me.stream("lattice"))
	}
	if err != nil {
		return nil, err
	}
	me.public = append(me.curve.PublicKey().Bytes(), public...)
	identities.Store(string(seed), me)
	return me, nil
}

// stream gives bytes that only I can make, the same ones for the same use.
func (me *identity) stream(use string, parts ...[]byte) io.Reader {
	s := sha3.NewSHAKE256()
	_, _ = s.Write(append([]byte("herdctrl "+use+"\x00"), me.seed...))
	for _, part := range parts {
		_, _ = s.Write(part)
	}
	return s
}

// keyOf names a public key. It is what people, links and GitHub hold, because the key itself is long.
func keyOf(public []byte) string {
	sum := sha256.Sum256(public)
	return base64.StdEncoding.EncodeToString(sum[:])
}

func newSecret() []byte {
	raw := make([]byte, 32)
	_, _ = rand.Read(raw)
	sum := sha256.Sum256(raw)
	return append(raw, sum[:]...)
}

func isSecret(secret []byte) bool {
	if len(secret) != 64 {
		return false
	}
	sum := sha256.Sum256(secret[:32])
	return bytes.Equal(sum[:], secret[32:])
}

func isKey(key string) bool {
	raw, err := base64.StdEncoding.DecodeString(key)
	return err == nil && len(raw) == sha256.Size
}

func (me *identity) cipher(public, start, lattice, secret []byte, from, to string) (cipher.AEAD, error) {
	other, err := ecdh.X25519().NewPublicKey(public[:32])
	if err != nil {
		return nil, err
	}
	curve, err := me.curve.ECDH(other)
	if err != nil {
		return nil, err
	}
	key, err := hkdf.Key(sha512.New, slices.Concat(lattice, curve, secret), start[:32], "herdctrl box\x00"+from+to+string(start[32:]), chacha20poly1305.KeySize)
	if err != nil {
		return nil, err
	}
	return chacha20poly1305.New(key)
}

// Every box has a key of its own, so the cipher's nonce can stay the same.
var noNonce [chacha20poly1305.NonceSize]byte

func (me *identity) seal(text, public, secret []byte) ([]byte, error) {
	if len(public) != publicSize {
		return nil, sorry("this key is damaged")
	}
	nonce := make([]byte, 32)
	_, _ = rand.Read(nonce)
	ciphertext, lattice, err := sntrup761.Encapsulate(me.stream("box", nonce, public), public[32:])
	if err != nil {
		return nil, err
	}
	start := append(nonce, ciphertext...)
	c, err := me.cipher(public, start, lattice, secret, keyOf(me.public), keyOf(public))
	if err != nil {
		return nil, err
	}
	return c.Seal(start, noNonce[:], text, nil), nil
}

// open also opens what I sealed myself, because I can make its secrets again.
func (me *identity) open(raw []byte, other Peer, mine bool) ([]byte, bool) {
	if len(raw) < boxStart+chacha20poly1305.Overhead || len(other.Public) != publicSize {
		return nil, false
	}
	start := raw[:boxStart]
	from, to := keyOf(other.Public), keyOf(me.public)
	var lattice []byte
	if mine {
		from, to = to, from
		again, secret, err := sntrup761.Encapsulate(me.stream("box", start[:32], other.Public), other.Public[32:])
		if err != nil || !bytes.Equal(again, start[32:]) {
			return nil, false
		}
		lattice = secret
	} else {
		lattice = me.decapsulate(start[32:])
	}
	for _, secret := range slices.Backward(other.Secrets) {
		if c, err := me.cipher(other.Public, start, lattice, secret, from, to); err == nil {
			if text, err := c.Open(nil, noNonce[:], raw[boxStart:], nil); err == nil {
				return text, true
			}
		}
	}
	return nil, false
}

// meet keeps someone's public key and a secret we agreed on. A task on its way may still need an older secret.
func (a *app) meet(key string, public, secret []byte) error {
	if len(public) != publicSize || keyOf(public) != key || !isSecret(secret) {
		return sorry("their key is damaged")
	}
	if other, err := ecdh.X25519().NewPublicKey(public[:32]); err != nil {
		return err
	} else if _, err := a.me.curve.ECDH(other); err != nil {
		return sorry("that key is not safe to use")
	}
	p := a.peers[key]
	p.Public = public
	p.Secrets = append(slices.DeleteFunc(p.Secrets, func(s []byte) bool { return bytes.Equal(s, secret) }), secret)
	p.Secrets = p.Secrets[max(0, len(p.Secrets)-mostSecrets):]
	a.peers[key] = p
	return a.write(peersFile, a.peers)
}

func (a *app) seal(v any, to string) ([]byte, error) {
	text, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	p := a.peers[to]
	if i := slices.IndexFunc(a.people, func(p Person) bool { return p.Key == to }); i >= 0 && a.held(a.people[i]) {
		return nil, a.stopped(a.people[i])
	}
	if len(p.Secrets) == 0 {
		return nil, sorry("the key of this person is missing here. Connect with them again")
	}
	return a.me.seal(text, p.Public, p.Secrets[len(p.Secrets)-1])
}

// open fills v and reports whether the box is exactly the one wanted.
func (a *app) open(raw []byte, other string, v interface{ header() Header }, want Header) bool {
	return a.openFrom(raw, a.peers[other], v, want)
}

func (a *app) openFrom(raw []byte, other Peer, v interface{ header() Header }, want Header) bool {
	text, ok := a.me.open(raw, other, want.From == a.key)
	if !ok || json.Unmarshal(text, v) != nil {
		return false
	}
	got := v.header()
	got.Sent = time.Time{}
	want.Sent = got.Sent
	return got == want
}
