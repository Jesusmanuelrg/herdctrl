package sntrup761

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"testing"
)

// xorshift gives the same bytes as the generator that OpenSSH's C code was run with.
type xorshift uint64

func (s *xorshift) Read(b []byte) (int, error) {
	for i := range b {
		*s ^= *s << 13
		*s ^= *s >> 7
		*s ^= *s << 17
		b[i] = byte(*s >> 32)
	}
	return len(b), nil
}

// The wanted hash covers what OpenSSH's sntrup761.c gives for 20 rounds with the same random bytes: every key,
// ciphertext and shared key, and what comes out of a damaged ciphertext and of a random one.
func TestSameAsOpenSSH(t *testing.T) {
	t.Parallel()
	random, all := xorshift(0x9e3779b97f4a7c15), sha256.New()
	for i := range 20 {
		public, private, err := GenerateKey(&random)
		if err != nil {
			t.Fatal(err)
		}
		ciphertext, shared, err := Encapsulate(&random, public)
		if err != nil {
			t.Fatal(err)
		}
		opened := Decapsulate(ciphertext, private)
		if !bytes.Equal(shared, opened) {
			t.Fatalf("round %d: the two sides have different keys", i)
		}
		for _, part := range [][]byte{public, private, ciphertext, shared, opened} {
			all.Write(part)
		}
		ciphertext[i*7%CiphertextSize] ^= 1 << (i % 8)
		all.Write(Decapsulate(ciphertext, private))
		_, _ = random.Read(ciphertext)
		all.Write(Decapsulate(ciphertext, private))
	}
	if got := hex.EncodeToString(all.Sum(nil)); got != "8bb3f3f8d19d2676c676df4f616502ef8cfed360e6574c48a5f57c3c52bda6cb" {
		t.Errorf("not what OpenSSH gives: %s", got)
	}
}
