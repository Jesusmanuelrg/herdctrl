// Package sntrup761 is Streamlined NTRU Prime, the post-quantum key exchange that OpenSSH uses. It is a port of
// OpenSSH's sntrup761.c, which its authors, Daniel J. Bernstein, Chitchanok Chuengsatiansup, Tanja Lange and
// Christine van Vredendaal, put in the public domain. No branch and no index depends on a secret.
package sntrup761

import (
	"crypto/sha512"
	"crypto/subtle"
	"encoding/binary"
	"io"
)

const (
	PublicKeySize  = 1158
	PrivateKeySize = 2*smallSize + PublicKeySize + smallSize + hashSize
	CiphertextSize = 1039

	p         = 761
	q         = 4591
	w         = 286
	q12       = (q - 1) / 2
	hashSize  = 32
	smallSize = (p + 3) / 4
)

type (
	small [p]int8  // each -1, 0 or 1
	field [p]int16 // each from -q12 to q12
)

// GenerateKey makes a key pair. The private key holds the public one.
func GenerateKey(random io.Reader) (public, private []byte, err error) {
	var g, gInverse small
	for {
		list, err := randomList(random)
		if err != nil {
			return nil, nil, err
		}
		for i, x := range list {
			g[i] = int8((x&0x3fffffff)*3>>30) - 1
		}
		if invert3(&gInverse, &g) == 0 {
			break
		}
	}
	f, err := randomShort(random)
	if err != nil {
		return nil, nil, err
	}
	rho := make([]byte, smallSize)
	if _, err := io.ReadFull(random, rho); err != nil {
		return nil, nil, err
	}
	var h, fInverse field
	invertQ(&fInverse, f)
	multiplyQ(&h, &fInverse, &g)
	public = encodeField(&h)
	private = append(encodeSmall(f), encodeSmall(&gInverse)...)
	private = append(private, public...)
	private = append(private, rho...)
	return public, append(private, hash(4, public)...), nil
}

// Encapsulate makes a new shared key, and the ciphertext that gives it to the owner of public. The same random bytes
// give the same two again.
func Encapsulate(random io.Reader, public []byte) (ciphertext, shared []byte, err error) {
	r, err := randomShort(random)
	if err != nil {
		return nil, nil, err
	}
	ciphertext, secret := hide(r, public[:PublicKeySize], hash(4, public[:PublicKeySize]))
	return ciphertext, session(1, secret, ciphertext), nil
}

// Decapsulate opens a ciphertext. A bad one gives a key that nobody else has, so the cipher around it must fail.
func Decapsulate(ciphertext, private []byte) (shared []byte) {
	f, gInverse := decodeSmall(private), decodeSmall(private[smallSize:])
	public := private[2*smallSize:][:PublicKeySize]
	rho := private[2*smallSize+PublicKeySize:][:smallSize]
	again, secret := hide(decrypt(ciphertext, f, gInverse), public, private[PrivateKeySize-hashSize:])
	same := subtle.ConstantTimeCompare(ciphertext, again)
	subtle.ConstantTimeCopy(1-same, secret, rho)
	return session(byte(same), secret, ciphertext)
}

func hide(r *small, public, publicHash []byte) (ciphertext, secret []byte) {
	var hr field
	multiplyQ(&hr, decodeField(public), r)
	for i, x := range hr {
		hr[i] = x - int16(freeze3(x))
	}
	secret = encodeSmall(r)
	return append(encodeRounded(&hr), hash(2, hash(3, secret), publicHash)...), secret
}

func decrypt(ciphertext []byte, f, gInverse *small) *small {
	var cf field
	multiplyQ(&cf, decodeRounded(ciphertext), f)
	var e, r small
	for i, x := range cf {
		e[i] = freeze3(freezeQ(3 * int32(x)))
	}
	multiply3(&r, &e, gInverse)
	weight := int32(0)
	for _, x := range r {
		weight += int32(x & 1)
	}
	good := ^nonzero(weight - w)
	for i := range r[:w] {
		r[i] = (r[i]^1)&int8(good) ^ 1
	}
	for i := w; i < p; i++ {
		r[i] &= int8(good)
	}
	return &r
}

func session(b byte, secret, ciphertext []byte) []byte { return hash(b, hash(3, secret), ciphertext) }

func hash(b byte, parts ...[]byte) []byte {
	h := sha512.New()
	h.Write([]byte{b})
	for _, part := range parts {
		h.Write(part)
	}
	return h.Sum(nil)[:hashSize]
}

func randomList(random io.Reader) (list [p]uint32, err error) {
	var raw [4 * p]byte
	_, err = io.ReadFull(random, raw[:])
	for i := range list {
		list[i] = binary.LittleEndian.Uint32(raw[4*i:])
	}
	return list, err
}

// randomShort gives a polynomial with exactly w coefficients that are not 0. Sorting shuffles them.
func randomShort(random io.Reader) (*small, error) {
	list, err := randomList(random)
	for i := range list {
		if i < w {
			list[i] &^= 1
		} else {
			list[i] = list[i]&^2 | 1
		}
	}
	sort(&list)
	var out small
	for i, x := range list {
		out[i] = int8(x&3) - 1
	}
	return &out, err
}

// sort is a sorting network, so what it does never depends on the numbers.
func sort(x *[p]uint32) {
	order := func(i, j int) {
		swap := uint32((int64(x[j])-int64(x[i]))>>63) & (x[i] ^ x[j])
		x[i] ^= swap
		x[j] ^= swap
	}
	const top = 512
	for step := top; step > 0; step >>= 1 {
		for i := range p - step {
			if i&step == 0 {
				order(i, i+step)
			}
		}
		for far := top; far > step; far >>= 1 {
			for i := range p - far {
				if i&step == 0 {
					order(i+step, i+far)
				}
			}
		}
	}
}

// negative and nonzero are -1 when x is so, and 0 when it is not.
func negative(x int32) int32 { return x >> 31 }
func nonzero(x int32) int32  { return (x | -x) >> 31 }

func freeze3(x int16) int8 { return int8(int32(x) - 3*((10923*int32(x)+16384)>>15)) }

func freezeQ(x int32) int16 {
	x -= q * ((14 * x) >> 16)
	x -= q * ((228 * x) >> 20)
	return int16(x - q*((58470*x+0x8000000)>>28))
}

func multiply3(h, f, g *small) {
	var fg [2*p - 1]int16
	for i, a := range f {
		row := fg[i:][:p]
		for j, b := range g {
			row[j] += int16(a) * int16(b)
		}
	}
	for i := p; i < len(fg); i++ {
		fg[i-p] += fg[i]
	}
	for i := p; i < len(fg); i++ {
		fg[i-p+1] += fg[i]
	}
	for i := range h {
		h[i] = freeze3(fg[i])
	}
}

func multiplyQ(h, f *field, g *small) {
	var fg [2*p - 1]int32
	for i, a := range f {
		row := fg[i:][:p]
		for j, b := range g {
			row[j] += int32(a) * int32(b)
		}
	}
	for i := p; i < len(fg); i++ {
		fg[i-p] += fg[i]
	}
	for i := p; i < len(fg); i++ {
		fg[i-p+1] += fg[i]
	}
	for i := range h {
		h[i] = freezeQ(fg[i])
	}
}

// invert3 is 0 when in has an inverse.
func invert3(out, in *small) int32 {
	var f, g, v, r [p + 1]int8
	r[0], f[0], f[p-1], f[p] = 1, 1, -1, -1
	for i, x := range in {
		g[p-1-i] = x
	}
	delta := int32(1)
	for range 2*p - 1 {
		copy(v[1:], v[:p])
		v[0] = 0
		sign := -g[0] * f[0]
		swap := negative(-delta) & nonzero(int32(g[0]))
		delta ^= swap & (delta ^ -delta)
		delta++
		for i := range f {
			t := int8(swap) & (f[i] ^ g[i])
			f[i] ^= t
			g[i] ^= t
			t = int8(swap) & (v[i] ^ r[i])
			v[i] ^= t
			r[i] ^= t
		}
		for i := range g {
			g[i] = freeze3(int16(g[i]) + int16(sign)*int16(f[i]))
			r[i] = freeze3(int16(r[i]) + int16(sign)*int16(v[i]))
		}
		copy(g[:], g[1:])
		g[p] = 0
	}
	for i := range out {
		out[i] = f[0] * v[p-1-i]
	}
	return nonzero(delta)
}

// invertQ gives 1/(3*in). Every short polynomial has an inverse.
func invertQ(out *field, in *small) {
	var f, g, v, r [p + 1]int16
	r[0], f[0], f[p-1], f[p] = reciprocal(3), 1, -1, -1
	for i, x := range in {
		g[p-1-i] = int16(x)
	}
	delta := int32(1)
	for range 2*p - 1 {
		copy(v[1:], v[:p])
		v[0] = 0
		swap := negative(-delta) & nonzero(int32(g[0]))
		delta ^= swap & (delta ^ -delta)
		delta++
		for i := range f {
			t := int16(swap) & (f[i] ^ g[i])
			f[i] ^= t
			g[i] ^= t
			t = int16(swap) & (v[i] ^ r[i])
			v[i] ^= t
			r[i] ^= t
		}
		f0, g0 := int32(f[0]), int32(g[0])
		for i := range g {
			g[i] = freezeQ(f0*int32(g[i]) - g0*int32(f[i]))
			r[i] = freezeQ(f0*int32(r[i]) - g0*int32(v[i]))
		}
		copy(g[:], g[1:])
		g[p] = 0
	}
	scale := int32(reciprocal(f[0]))
	for i := range out {
		out[i] = freezeQ(scale * int32(v[p-1-i]))
	}
}

func reciprocal(x int16) int16 {
	out := x
	for range q - 3 {
		out = freezeQ(int32(x) * int32(out))
	}
	return out
}

func encodeSmall(f *small) []byte {
	out := make([]byte, smallSize)
	for i, x := range f {
		out[i/4] |= byte(x+1) << (2 * (i % 4))
	}
	return out
}

func decodeSmall(in []byte) *small {
	var f small
	for i := range f {
		f[i] = int8(in[i/4]>>(2*(i%4))&3) - 1
	}
	return &f
}

func encodeField(f *field) []byte {
	var r, m [p]uint16
	for i, x := range f {
		r[i], m[i] = uint16(x+q12), q
	}
	return encode(nil, r[:], m[:])
}

func decodeField(in []byte) *field {
	var f field
	for i, x := range decode(in, every(q)) {
		f[i] = int16(x) - q12
	}
	return &f
}

func encodeRounded(f *field) []byte {
	var r, m [p]uint16
	for i, x := range f {
		r[i], m[i] = uint16(int32(x+q12)*10923>>15), (q+2)/3
	}
	return encode(nil, r[:], m[:])
}

func decodeRounded(in []byte) *field {
	var f field
	for i, x := range decode(in, every((q+2)/3)) {
		f[i] = int16(x)*3 - q12
	}
	return &f
}

func every(m uint16) []uint16 {
	out := make([]uint16, p)
	for i := range out {
		out[i] = m
	}
	return out
}

// encode writes numbers r, each under its m, in as few bytes as it can: it joins them in pairs until one is left.
func encode(out []byte, r, m []uint16) []byte {
	if len(r) == 1 {
		for r, m := r[0], uint32(m[0]); m > 1; m = (m + 255) >> 8 {
			out = append(out, byte(r))
			r >>= 8
		}
		return out
	}
	var r2, m2 []uint16
	for i := 0; i+1 < len(r); i += 2 {
		joined, limit := uint32(r[i])+uint32(r[i+1])*uint32(m[i]), uint32(m[i+1])*uint32(m[i])
		for limit >= 16384 {
			out = append(out, byte(joined))
			joined, limit = joined>>8, (limit+255)>>8
		}
		r2, m2 = append(r2, uint16(joined)), append(m2, uint16(limit))
	}
	if len(r)%2 == 1 {
		r2, m2 = append(r2, r[len(r)-1]), append(m2, m[len(m)-1])
	}
	return encode(out, r2, m2)
}

func decode(in []byte, m []uint16) []uint16 {
	if len(m) == 1 {
		x := uint32(0)
		if m[0] > 1 {
			x = uint32(in[0])
		}
		if m[0] > 256 {
			x += uint32(in[1]) << 8
		}
		_, r := divide(x, m[0])
		return []uint16{r}
	}
	var m2 []uint16
	var low, scale []uint32
	for i := 0; i+1 < len(m); i += 2 {
		limit := uint32(m[i]) * uint32(m[i+1])
		bottom, times := uint32(0), uint32(1)
		for limit >= 16384 {
			bottom, times = bottom+uint32(in[0])*times, times<<8
			in, limit = in[1:], (limit+255)>>8
		}
		m2, low, scale = append(m2, uint16(limit)), append(low, bottom), append(scale, times)
	}
	if len(m)%2 == 1 {
		m2 = append(m2, m[len(m)-1])
	}
	joined := decode(in, m2)
	out := make([]uint16, 0, len(m))
	for i := range low {
		high, r0 := divide(low[i]+scale[i]*uint32(joined[i]), m[2*i])
		_, r1 := divide(high, m[2*i+1])
		out = append(out, r0, r1)
	}
	if len(m)%2 == 1 {
		out = append(out, joined[len(joined)-1])
	}
	return out
}

// divide does x/m without the processor's own division, whose time can depend on x.
func divide(x uint32, m uint16) (quotient uint32, rest uint16) {
	v := uint64(0x80000000 / uint32(m))
	for range 2 {
		part := uint32(uint64(x) * v >> 31)
		x -= part * uint32(m)
		quotient += part
	}
	x -= uint32(m)
	under := uint32(negative(int32(x)))
	return quotient + 1 + under, uint16(x + under&uint32(m))
}
