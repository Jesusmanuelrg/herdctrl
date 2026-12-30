// Package pact is what the app and the site both have to say in the same way: the words that a refusal goes by, the limits
// that both keep, and the exact bytes of what one signs, seals or proves and the other checks. The app's repository is its
// home. The site's has an exact copy, which scripts/shared.sh makes there and a test compares.
//
// Older apps are out there, and they do not change. So a word or a format that is here stays, and new ones come next to it.
package pact

import (
	"bytes"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/hpke"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"
)

// The words of the site's refusals that a computer acts on. A person reads the text that comes with them.
const (
	Changed  = "changed"
	Held     = "held"
	Refused  = "refused"
	Unproven = "prove"
	NoProof  = "proof"
	Asks     = "asks"
)

const (
	Wait       = 50 * time.Second // that one question may wait for news
	MostFile   = 32 << 20         // bytes of one sealed file
	MostNote   = 4 << 20          // bytes of what the computers of one person share
	MostName   = 40               // letters of a computer's name
	CodeLasts  = 10 * time.Minute // to link another computer with a code
	MostFaults = 7 * 24           // of one kind in one report: an app counts each once an hour and keeps it for a week
)

// PlanWord is what the name of a plan looks like.
var PlanWord = regexp.MustCompile(`^[A-Za-z0-9 +]{0,24}$`)

// Tiers are the plans that belong to one person, by the agent and the name that it gives them. One that is not here counts
// as a company's.
var Tiers = map[string]string{
	"claude pro": "Pro", "claude max": "Max", "claude max_5x": "Max 5x", "claude max_20x": "Max 20x",
	"codex free": "Free", "codex go": "Go", "codex plus": "Plus", "codex pro": "Pro", "codex prolite": "Pro Lite", "codex promax": "Pro Max",
}

const proof = "herdctrl line proof"

// Proof shows that whoever made it holds the key that goes with public. Both ends can make it from the secret that they
// share, and it is worth nothing at another address.
func Proof(shared, nonce []byte, address string, public, server []byte) ([]byte, error) {
	key, err := hkdf.Key(sha256.New, shared, nonce, proof, 32)
	if err != nil {
		return nil, err
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(proof + "\n" + address + "\n"))
	mac.Write(public)
	mac.Write(server)
	return mac.Sum(nil), nil
}

// MachineText is what the keeper signs about a machine's key: also whose machine it is, as a number on GitHub. Without that,
// anyone could pass off their own machine as somebody else's.
func MachineText(account int64, key []byte) []byte {
	return fmt.Appendf(nil, "herdctrl cloud machine\n%d\n%s", account, key)
}

// IdentityFiles are the files of the app that make someone themselves to their teammates.
var IdentityFiles = []string{"key", "people.json", "peers.json", "settings.json", "github.json"}

var identity = []byte("herdctrl-cloud identity")

// SealIdentity closes those files for the machine that made this key, and OpenIdentity opens them there.
func SealIdentity(key, text []byte) ([]byte, error) {
	public, err := hpke.MLKEM768X25519().NewPublicKey(key)
	if err != nil {
		return nil, err
	}
	return hpke.Seal(public, hpke.HKDFSHA256(), hpke.ChaCha20Poly1305(), identity, text)
}

func OpenIdentity(private, sealed []byte) ([]byte, error) {
	key, err := hpke.MLKEM768X25519().NewPrivateKey(private)
	if err != nil {
		return nil, err
	}
	text, err := hpke.Open(key, hpke.HKDFSHA256(), hpke.ChaCha20Poly1305(), identity, sealed)
	if err != nil {
		return nil, errors.New("this was not sealed for this machine")
	}
	return text, nil
}

// Release is a version of the app, with the SHA-256 of each file. The address of the site that it is for is among them,
// under the name "site".
type Release struct {
	Version string
	Sums    map[string]string
}

const release = "herdctrl release"

// VersionName finds the three numbers of a version.
var VersionName = regexp.MustCompile(`^(\d{1,6})\.(\d{1,6})\.(\d{1,6})$`)

// Sign gives the list that ReadRelease reads: the signature, and below it what that covers.
func (r Release) Sign(key ed25519.PrivateKey) []byte {
	text := release + "\n" + r.Version + "\n"
	for _, name := range slices.Sorted(maps.Keys(r.Sums)) {
		text += r.Sums[name] + "  " + name + "\n"
	}
	return []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(key, []byte(text))) + "\n" + text)
}

func ReadRelease(data []byte, key string) (Release, error) {
	signed, text, _ := bytes.Cut(data, []byte("\n"))
	public, _ := base64.StdEncoding.DecodeString(key)
	signature, _ := base64.StdEncoding.DecodeString(string(signed))
	if len(public) != ed25519.PublicKeySize || !ed25519.Verify(public, text, signature) {
		return Release{}, errors.New("the new version is not signed by herdctrl")
	}
	lines := strings.Split(strings.TrimSuffix(string(text), "\n"), "\n")
	if len(lines) < 3 || lines[0] != release || !VersionName.MatchString(lines[1]) {
		return Release{}, errors.New("herdctrl does not know this list of a new version")
	}
	r := Release{lines[1], map[string]string{}}
	for _, line := range lines[2:] {
		if sum, name, ok := strings.Cut(line, "  "); ok {
			r.Sums[name] = sum
		}
	}
	return r, nil
}
