package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"herdctrl/internal/check"
)

type Person struct {
	Name, Key string
	Rule      Rule
	Places    []string  // owners such as github.com/acme, or projects such as github.com/jan/weekend
	GitHub    Account   // who GitHub says they are, or empty
	Met       time.Time `json:",omitzero"`  // when the invitation was made that connected us last
	Held      string    `json:",omitempty"` // another key that the line names for them. Until we connect again, theirs here is no good
	Before    []string  `json:",omitempty"` // the keys they had. Whoever has one of those computers does not come back with it
	Same      []string  `json:",omitempty"` // the keys of people who came later and may be this one. Until I say so or not, nothing goes either way
}

// Header sits inside every box. From and To name public keys.
type Header struct {
	Kind, ID, From, To string
	Sent               time.Time
}

func (h Header) header() Header { return h }

type Task struct {
	Header
	Title, Message, Base string
	Model                string `json:",omitempty"` // the Claude model it began with, such as "opus"
	Patch                []byte
	Withheld             []Withheld
}

type Result struct {
	Header
	Summary, Note string
	Patch         []byte
	Withheld      []Withheld
}

// Claim is the taker's answer to a task. While there is none, the sender can still take the task back unseen.
type Claim struct {
	Header
	Declined bool
	Why      check.Why `json:",omitempty"` // nobody's agent should do this task
	Computer string    `json:",omitempty"` // which one of the taker's has the task
}

// Question is what the taker's agent must know from the sender before it goes on.
type Question struct {
	Header
	Text string
}

// Reply is the sender's answer. Of is the digest of the question's box, so an old one answers nothing else.
type Reply struct {
	Header
	Of, Text string
}

type app struct {
	home     string
	me       *identity
	key      string // the name of my public key
	people   []Person
	peers    map[string]Peer // by key
	settings Settings
	plans    map[string]Plan
	resting  map[string]Resting // by plan
	removed  []Gone
	site     Cloud   // as cloud.json was, for the rules of my companies
	github   Account // mine, when I signed in
	changing bool    // change holds the lock
	yes      bool
}

var personName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,39}$`)

// load reads my key and people, and makes the key the first time.
func load(yes bool) (*app, error) {
	home, err := herdctrlHome()
	if err != nil {
		return nil, err
	}
	return loadFrom(home, yes)
}

func loadFrom(home string, yes bool) (*app, error) {
	path := filepath.Join(home, keyFile)
	if err := (&app{home: home}).finishJoin(); err != nil {
		return nil, err
	}
	text, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		seed := make([]byte, seedSize)
		_, _ = rand.Read(seed)
		text = []byte(base64.StdEncoding.EncodeToString(seed))
		err = writeFile(path, text)
	}
	if err != nil {
		return nil, err
	}
	seed, _ := base64.StdEncoding.DecodeString(string(text))
	me, err := identityOf(seed)
	if err != nil {
		return nil, damaged{keyFile, fmt.Errorf("the key file %s is damaged", path)}
	}
	a := &app{home: home, yes: yes, me: me, key: keyOf(me.public)}
	return a, a.reload()
}

// reload reads what change protects.
func (a *app) reload() error {
	a.removed, a.people, a.peers, a.settings, a.github, a.plans, a.resting = nil, nil, map[string]Peer{}, defaults(), Account{}, map[string]Plan{}, map[string]Resting{}
	if err := errors.Join(a.read(removedFile, &a.removed), a.read(peopleFile, &a.people), a.read(peersFile, &a.peers), a.read(settingsFile, &a.settings), a.read(gitHubFile, &a.github), a.read(plansFile, &a.plans), a.read(restsFile, &a.resting)); err != nil {
		return err
	}
	// With a new key file, nobody showed that this key is mine.
	if a.github.Key != a.key {
		a.github = Account{}
	}
	a.site, _ = a.cloud()
	a.settings = a.settings.filled().meets()
	for i := range a.people {
		a.people[i].Rule = a.people[i].Rule.filled()
	}
	return nil
}

// change lets one herdctrl at a time change my people, settings and invitations: the watcher, the app's page and
// each command. It reads them again first, so that nobody writes back what they read before another's change.
func (a *app) change() (done func(), err error) {
	if a.changing {
		return func() {}, nil
	}
	file, err := a.alone()
	if err != nil {
		return nil, err
	}
	now, err := os.ReadFile(filepath.Join(a.home, keyFile))
	if seed, _ := base64.StdEncoding.DecodeString(string(now)); errors.Is(err, fs.ErrNotExist) {
		err = nil
	} else if err == nil && !bytes.Equal(seed, a.me.seed) {
		err = sorry("this computer just joined your others. Try again")
	}
	if err == nil {
		err = a.reload()
	}
	if err != nil {
		file.Close()
		return nil, err
	}
	a.changing = true
	return func() { a.changing = false; file.Close() }, nil
}

// alone waits until no other herdctrl changes my files. Closing the file lets the next one.
func (a *app) alone() (*os.File, error) {
	file, err := lockFile(filepath.Join(a.home, changesFile), 1000, 10*time.Millisecond)
	if errors.Is(err, errLocked) {
		err = sorry("another herdctrl is busy. Try again in a moment")
	}
	return file, err
}

func (a *app) setName(name string) error {
	if name == "" {
		name = a.settings.Name
	}
	if !personName.MatchString(name) {
		return sorry("give a name with letters, digits, dots, dashes or underscores: herdctrl me <name>")
	}
	if name != a.settings.Name {
		done, err := a.change()
		if err != nil {
			return err
		}
		defer done()
		a.settings.Name = name
		if err := a.saveSettings(); err != nil {
			return err
		}
	}
	fmt.Printf("You are %s. Your key is %s\n", name, a.key)
	return nil
}

// taskID is made from the content with the sender's key: the same task gets the same ID, and the sender can
// tell later that a task on the remote is the one they sent.
func (a *app) taskID(t Task) (string, error) {
	t.ID, t.Sent = "", time.Time{}
	text, err := json.Marshal(t)
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, a.me.seed)
	mac.Write(text)
	return hex.EncodeToString(mac.Sum(nil)[:8]), nil
}

func random() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
