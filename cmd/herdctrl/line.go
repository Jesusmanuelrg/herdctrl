package main

import (
	"crypto/ecdh"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"herdctrl/internal/pact"
)

// The line carries boxes through the cloud, for people who linked it. It says at once when something changed, and knows
// which of my computers works on a task. It can open nothing, and herdctrl believes nothing it says that a box does not
// prove: a list only says where to look.

const (
	lineLimit  = 5 * time.Minute // for a change or a file, which can be large
	longList   = 8 << 20
	relinkWait = 5 * time.Minute // between two tries to send my identity to a new machine
)

var (
	errChanged = sorry("the task changed just now")
	errUnsure  = sorry("herdctrl.com gave no answer, so this may have arrived all the same")
	sumName    = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// online is everything that is mine on the line, as it answers.
type online struct {
	Seen   string
	Boxes  []lineBox
	Reach  map[string][]string // by project, the keys of the people that the line can reach
	Relink bool
	// Me and People are accounts on GitHub, which everyone showed when they linked. People is by key. A machine does not
	// hear them.
	Me     Account
	People map[string]Account
	// What my Settings show. A machine does not hear it.
	Plans   []CloudPlan
	Helping []string
	// My computers, the one that asks to be one of them, and the version of the shared note. A machine hears none of it, and
	// without Computers the cloud is an older one, which knows one computer of each person.
	Computers []Computer
	Joining   *Newcomer
	Note      int64
}

type lineBox struct {
	ID, From, To, Repo string
	Version            int64
	Mine               bool              // this computer works on it
	Files              map[string]string // the SHA-256 of each
}

func (b lineBox) tip() string { return fmt.Sprintf("%s/%d", b.ID, b.Version) }

// line is what this process knows of the line with one session.
type line struct {
	Cloud
	me      *identity
	files   string // the folder with sealed files that came before
	proving sync.Mutex

	sync.Mutex // for the rest
	proved     time.Time
	last       online
	quiet      time.Time // until then, no look waits for it
	handed     bool      // my identity went to the new machine that Relink is about
	leaving    time.Time // when it last tried to take my key off GitHub
	here       string    // the digest of what the line last heard about this computer
	hereAt     time.Time
}

var lines sync.Map

// line gives none while no cloud is linked.
func (a *app) line() (*line, error) {
	c, err := a.cloud()
	if err != nil || c.Session == "" {
		return nil, err
	}
	l, _ := lines.LoadOrStore(strings.Join([]string{a.home, a.key, c.URL, c.Session}, "\n"),
		&line{Cloud: c, me: a.me, files: filepath.Join(a.home, lineDir)})
	return l.(*line), nil
}

// ask sends one question. When the line does not know that I hold my key, it hears the proof once and is asked again.
func (l *line) ask(method, path string, body any, most int64, silence, limit time.Duration) ([]byte, error) {
	began := time.Now()
	answer, err := l.request(method, path, body, most, silence, limit)
	if errors.Is(err, errUnlinked) || refusedAs(err, pact.Unproven) {
		if err = l.prove(began); err == nil {
			answer, err = l.request(method, path, body, most, silence, limit)
		}
	}
	l.Lock()
	defer l.Unlock()
	if errors.Is(err, errSilent) {
		l.quiet = time.Now().Add(askAgain)
	} else if err == nil && began.After(l.proved) {
		l.proved = began
	}
	return answer, err
}

// tell asks for something small, as post does, with the proof when the line wants one.
func (l *line) tell(path string, body, into any) error {
	answer, err := l.ask("POST", path, body, mostSmall, remoteLimit, lineLimit)
	if err == nil && into != nil {
		err = understand(answer, into)
	}
	return err
}

// prove shows that this computer holds my key, unless it did so since then. The address is in the proof, so it is worth
// nothing to another site.
func (l *line) prove(since time.Time) error {
	l.proving.Lock()
	defer l.proving.Unlock()
	l.Lock()
	done := l.proved.After(since)
	l.Unlock()
	if done {
		return nil
	}
	err := l.proveOnce()
	// Another herdctrl here, such as a command beside the app, can ask at the same moment, and then only the last question
	// counts.
	for tries := 1; tries < 4 && refusedAs(err, pact.NoProof); tries++ {
		time.Sleep(rand.N(time.Duration(tries) * 200 * time.Millisecond))
		err = l.proveOnce()
	}
	if err == nil {
		l.Lock()
		l.proved = time.Now()
		l.Unlock()
	}
	return err
}

func (l *line) proveOnce() error {
	var hello struct{ Server, Nonce []byte }
	if err := l.post("/line/hello", map[string][]byte{"public": l.me.public}, &hello); err != nil {
		return err
	}
	proof, err := l.me.lineProof(l.URL, hello.Server, hello.Nonce)
	if err == nil {
		err = l.post("/line/prove", map[string][]byte{"proof": proof}, nil)
	}
	return err
}

// known proves my key when the line may not have it yet.
func (l *line) known() error {
	l.Lock()
	proved := !l.proved.IsZero()
	l.Unlock()
	if proved {
		return nil
	}
	return l.prove(time.Now())
}

func (me *identity) lineProof(address string, server, nonce []byte) ([]byte, error) {
	other, err := ecdh.X25519().NewPublicKey(server)
	if err != nil || len(nonce) != 32 {
		return nil, sorry("herdctrl.com asked this computer to show who it is in a way that herdctrl does not know, so it did not. Update herdctrl")
	}
	shared, err := me.curve.ECDH(other)
	if err != nil {
		return nil, err
	}
	return pact.Proof(shared, nonce, address, me.public, server)
}

// list asks for everything that is mine. With the name of an earlier answer, the line waits until there is something else.
func (l *line) list(seen string) (online, error) {
	path, silence := "/line/boxes", remoteLimit
	if seen != "" {
		path += fmt.Sprintf("?seen=%s&wait=%d", url.QueryEscape(seen), int(pact.Wait.Seconds()))
		silence += pact.Wait
	}
	var got online
	answer, err := l.ask("GET", path, nil, longList, silence, lineLimit)
	if err == nil {
		err = understand(answer, &got)
	}
	if err != nil {
		return online{}, err
	}
	got.Boxes = slices.DeleteFunc(got.Boxes, func(b lineBox) bool { return !b.whole() })
	got.Me = got.Me.named()
	got.Computers = slices.DeleteFunc(got.Computers, func(c Computer) bool { return !computerID.MatchString(c.ID) })
	for i, c := range got.Computers {
		got.Computers[i] = c.known()
	}
	if n := got.Joining; n != nil {
		if n.System = kindOf(n.System); !computerID.MatchString(n.ID) {
			got.Joining = nil
		}
	}
	for key, who := range got.People {
		if got.People[key] = who.named(); got.People[key].ID == 0 {
			delete(got.People, key)
		}
	}
	l.Lock()
	defer l.Unlock()
	l.last, l.quiet = got, time.Time{}
	l.handed = l.handed && got.Relink
	return got, nil
}

func (l *line) heard() online {
	l.Lock()
	defer l.Unlock()
	return l.last
}

// isQuiet says whether it gave no answer a moment ago, so that nothing waits for it now.
func (l *line) isQuiet() bool {
	l.Lock()
	defer l.Unlock()
	return time.Now().Before(l.quiet)
}

// leaves says whether it is time to take my key off GitHub, and counts it as tried.
func (l *line) leaves(now time.Time) bool {
	l.Lock()
	defer l.Unlock()
	if now.Sub(l.leaving) <= cloudAgain {
		return false
	}
	l.leaving = now
	return true
}

// whoIsWho is what the line last said about accounts, or says now when that has to be fresh. It is empty without a link.
func (a *app) whoIsWho(fresh bool) (online, error) {
	l, err := a.line()
	if l == nil {
		return online{}, err
	}
	if last := l.heard(); last.Seen != "" && !fresh {
		return last, nil
	}
	return l.list("")
}

// advised puts people in the order in which the line would ask them: whoever can start now comes first. Only it knows
// whose machine can. Without an answer they stay as they are.
func (a *app) advised(people []Person, project, agent string) []Person {
	repo, ok := strings.CutPrefix(project, onGitHub+"/")
	l, _ := a.line()
	if l == nil || l.Machine || !ok || len(people) < 2 {
		return people
	}
	if l.isQuiet() {
		return people
	}
	var got struct{ Keys []string }
	if l.tell("/line/route", map[string]string{"repo": repo, "agent": agentOf(agent)}, &got) != nil {
		return people
	}
	turn := func(p Person) int {
		if i := slices.Index(got.Keys, p.Key); i >= 0 {
			return i
		}
		return len(got.Keys)
	}
	slices.SortStableFunc(people, func(x, y Person) int { return turn(x) - turn(y) })
	return people
}

// whole says whether a box looks as it must. Its ID and its sums become names of files here.
func (b lineBox) whole() bool {
	for _, sum := range b.Files {
		if !sumName.MatchString(sum) {
			return false
		}
	}
	return taskName.MatchString(b.ID) && b.Version > 0
}

// file gives one sealed file of a box. Files that are here already are not asked for again.
func (l *line) file(b lineBox, kind string) ([]byte, error) {
	path := filepath.Join(l.files, b.Files[kind])
	if data, err := os.ReadFile(path); err == nil && digest(data) == b.Files[kind] {
		return data, nil
	}
	data, err := l.ask("GET", "/line/boxes/"+b.tip()+"/"+kind, nil, pact.MostFile, remoteLimit, lineLimit)
	if refusedAs(err, pact.Changed) {
		return nil, errChanged
	} else if err != nil {
		return nil, err
	}
	if digest(data) != b.Files[kind] {
		return nil, sorry("herdctrl.com gave another file than it said, so herdctrl did not take it. Try again")
	}
	return data, writeFile(path, data)
}

// lineLook is what the line has for me in one look.
type lineLook struct {
	*line  // none without a link
	online // the last that is known, when away says why there is nothing newer
	away   error
}

// lookOnLine asks for the list and brings in the files of the boxes between me and my people. When the line gave no answer a
// moment ago, nothing waits for it, and what is known stays.
func (a *app) lookOnLine() lineLook {
	l, err := a.line()
	if l == nil {
		return lineLook{away: err}
	}
	look := lineLook{l, l.heard(), errAway}
	look.Boxes = a.withMyPeople(look.Boxes)
	if l.isQuiet() {
		return look
	}
	for range 3 { // A box can change between the list and its files.
		var list online
		if list, look.away = l.list(""); look.away != nil {
			return look
		}
		l.tidy(list)
		list.Boxes = a.withMyPeople(list.Boxes)
		if look.away = l.bring(list.Boxes); look.away == nil {
			look.online = list
			return look
		} else if !errors.Is(look.away, errChanged) {
			return look
		}
	}
	return look
}

func (a *app) withMyPeople(boxes []lineBox) (some []lineBox) {
	for _, b := range boxes {
		if slices.ContainsFunc(a.people, func(p Person) bool { return b.From == p.Key && b.To == a.key || b.From == a.key && b.To == p.Key }) {
			some = append(some, b)
		}
	}
	return some
}

func (l *line) bring(boxes []lineBox) error {
	problems := make([]error, len(boxes))
	each(boxes, func(i int, b lineBox) {
		for _, kind := range kinds {
			if b.Files[kind] != "" {
				if _, err := l.file(b, kind); err != nil && !errors.Is(err, errTooLarge) {
					problems[i] = err
					return
				}
			}
		}
	})
	return errors.Join(problems...)
}

// tidy deletes the files of boxes that are over. Another herdctrl may still read one that just went.
func (l *line) tidy(list online) {
	left, _ := os.ReadDir(l.files)
	for _, f := range left {
		used := slices.ContainsFunc(list.Boxes, func(b lineBox) bool { return slices.Contains(slices.Collect(maps.Values(b.Files)), f.Name()) })
		if info, err := f.Info(); err == nil && !used && time.Since(info.ModTime()) > 10*time.Minute {
			os.Remove(filepath.Join(l.files, f.Name()))
		}
	}
}

// in gives what the line carries in a project, or nothing when it does not go there.
func (k lineLook) in(p Project) []cargo {
	if k.line == nil || p.Host != onGitHub {
		return nil
	}
	return []cargo{onLine{k.line, p.Owner + "/" + p.Repo, k.online, k.away, lineLimit}.cargo()}
}

// sure says whether a box that is not in the list is gone.
func (k lineLook) sure() bool { return k.line != nil && k.away == nil }

// alone says whether this is my cloud machine. It may not write to a remote, so tasks there wait for my own computer.
func (k lineLook) alone() bool { return k.line != nil && k.Machine }

// carriers gives what each carrier of a project has. Boxes are what its remote answered, or nil when it did not.
func (k lineLook) carriers(r repo, boxes map[string]string) []cargo {
	from := k.in(r.project())
	if boxes != nil && !k.alone() {
		from = append(from, cargo{by: r, versions: boxes})
	}
	return from
}

func (k lineLook) reaches(p Project, key string) bool {
	return k.sure() && p.Host == onGitHub && slices.Contains(k.Reach[p.Owner+"/"+p.Repo], key)
}

// onLine is the line as the carrier of one project's boxes.
type onLine struct {
	*line
	repo  string
	has   online
	away  error // then nothing here waits for the line once more
	limit time.Duration
}

func (o onLine) cargo() cargo {
	c := cargo{by: o, versions: map[string]string{}, elsewhere: map[string]bool{}}
	for _, b := range o.has.Boxes {
		if b.Repo == o.repo {
			c.versions[b.ID], c.elsewhere[b.ID] = b.tip(), !b.Mine && b.Files["claim"] != ""
		}
	}
	return c
}

func (o onLine) now(id string) (cargo, error) {
	boxes, err := o.look(id)
	o.has.Boxes = boxes
	return o.cargo(), err
}

// look asks for one box as it is at this moment. It gives none when the box is gone.
func (o onLine) look(id string) ([]lineBox, error) {
	if o.away != nil {
		return nil, o.away
	}
	has, err := o.list("")
	return slices.DeleteFunc(slices.Clone(has.Boxes), func(b lineBox) bool { return b.ID != id }), err
}

func (o onLine) read(versions map[string]string, kinds []string, use func(name, kind string, data []byte)) error {
	for _, b := range o.has.Boxes {
		if versions[b.ID] != b.tip() {
			continue
		}
		for _, kind := range kinds {
			if b.Files[kind] == "" {
				continue
			}
			data, err := o.file(b, kind)
			if errors.Is(err, errTooLarge) {
				continue
			} else if err != nil {
				return err
			}
			use(b.ID, kind, data)
		}
	}
	return nil
}

// change sends only what is new, because the line keeps the rest. When no answer comes, the list says whether it arrived.
func (o onLine) change(p *parcel, do string, files map[string][]byte) (tip string, err error) {
	if o.away != nil {
		return "", o.away
	}
	for _, data := range files {
		if err := maySend(data); err != nil {
			return "", err
		}
	}
	var version int64
	if p.tip != "" {
		if _, err := fmt.Sscanf(p.tip, p.ID+"/%d", &version); err != nil {
			return "", err
		}
	}
	made := lineBox{ID: p.ID}
	err = o.do(p.ID, map[string]any{"do": do, "version": version, "to": p.To, "repo": o.repo, "files": files}, &made)
	if err == nil {
		return made.tip(), nil
	}
	if !errors.Is(err, errUnsure) {
		return "", err
	}
	boxes, silent := o.look(p.ID)
	if silent != nil {
		return "", err
	}
	for _, b := range boxes {
		arrived := p.tip == "" || b.Version == version+1
		for kind, data := range p.brings(do, files) {
			arrived = arrived && b.Files[kind] == digest(data)
		}
		if arrived {
			return b.tip(), nil
		}
	}
	return "", errAway
}

func (o onLine) drop(id, tip string) error {
	if o.away != nil {
		return o.away
	}
	var version int64
	if _, err := fmt.Sscanf(tip, id+"/%d", &version); err != nil {
		return err
	}
	err := o.do(id, map[string]any{"do": "drop", "version": version}, &lineBox{})
	if err != nil {
		if box, silent := o.now(id); silent == nil && len(box.versions) == 0 {
			return nil
		}
	}
	return err
}

// do asks for one change. It fails with errUnsure when the change may have been made all the same.
func (o onLine) do(id string, change map[string]any, made *lineBox) error {
	answer, err := o.ask("POST", "/line/boxes/"+id, change, mostSmall, remoteLimit, o.limit)
	var no refusal
	switch {
	case refusedAs(err, pact.Held):
		return errHeld
	case refusedAs(err, pact.Changed):
		return errChanged
	case errors.Is(err, errCut), errors.Is(err, errSilent), errors.As(err, &no) && no.status >= 500:
		return errUnsure
	case err != nil:
		return err
	}
	if json.Unmarshal(answer, made) != nil || made.Version < 1 {
		return errUnsure
	}
	made.ID = id
	return nil
}

func (o onLine) cloud() bool { return true }

func (o onLine) within(limit time.Duration) carrier {
	o.limit = limit
	return o
}

// shown puts down what the line last said for my Settings, so that they show it also before the first answer. A new link
// asks, so that it shows everything from the start.
func (l *line) shown(c *Cloud) {
	last := l.heard()
	if last.Seen == "" && !c.Ready {
		last, _ = l.list("")
	}
	if last.Seen != "" {
		c.Plans, c.Helping = last.Plans, last.Helping
	}
	for _, mine := range last.Computers {
		if mine.This {
			c.Computer = mine.ID
		}
	}
}

// relinks says whether my identity must go to a new machine now. It counts as done, until the line says otherwise.
func (l *line) relinks(since time.Duration) bool {
	l.Lock()
	defer l.Unlock()
	now := l.last.Relink && (!l.handed || since >= relinkWait)
	l.handed = l.handed || now
	return now
}

// publicName is what this one calls itself in a claim: its public name on the line, or nothing while it has none.
func (a *app) publicName() string {
	if a.site.Machine {
		return "machine"
	}
	return a.site.Computer
}

// others says whether another computer of mine claimed a task. The claim itself says so, and only my computers can make one.
// One from an older herdctrl does not, and there the line's word counts.
func (a *app) others(p *parcel) bool {
	if p.claim != nil && p.claim.Computer != "" {
		return p.claim.Computer != a.publicName()
	}
	return p.claim != nil && p.elsewhere
}

// elsewhere says whether another computer of mine, such as my cloud machine, works on a task, so that this one leaves it
// alone. A claim that was made here counts as mine also after this computer was linked anew. A note that something began by
// itself, but without a claim, comes from the cloud: it saw that my computer is off, and lets its machine go on.
func (a *app) elsewhere(p *parcel) bool {
	if !a.others(p) || p.declined() {
		return false
	}
	var taken Taken
	if a.read(takenFile(p), &taken) != nil {
		return true
	}
	return taken.Claim != digest(p.rawClaim) && !(taken.Alone && taken.Claim == "")
}

// waitOnLine keeps one question open on the line while this computer is linked, and looks as soon as something changed. It
// also tells the line that this computer is there, so a long look must not hold it up.
func (s *server) waitOnLine() {
	seen, session, failed := "", "", 0
	for {
		// A cheap reading, because most people have no cloud.
		if c, err := (&app{home: s.home}).cloud(); err != nil || c.Session == "" {
			time.Sleep(time.Second)
			continue
		} else if c.Anew {
			a, err := load(true)
			if err == nil {
				err = a.goAnew()
			}
			if err != nil {
				if errors.Is(err, errUnlinked) && a.lostCloud(c.Session) == nil {
					s.lookSoon()
				}
				failed++
				time.Sleep(min(time.Second<<min(failed, 6), time.Minute))
			} else {
				s.lookSoon()
			}
			continue
		} else if c.Asks {
			time.Sleep(s.askOthers())
			continue
		} else if c.Session != session {
			seen, session, failed = "", c.Session, 0
		}
		began := time.Now()
		a, l, got, err := s.askLine(seen)
		switch {
		case err != nil:
			if errors.Is(err, errUnlinked) && l != nil && a.lostCloud(l.Session) == nil || refusedAs(err, pact.Asks) && a.mustAsk(l.Session) == nil {
				s.lookSoon()
			}
			failed++
			wait := min(time.Second<<min(failed, 6), time.Minute)
			time.Sleep(wait/2 + rand.N(wait/2)) // Computers that lost the line together do not come back together.
			continue
		case got.Seen != seen:
			seen = got.Seen
			s.again() // A look can take a while, and someone may wait at the other computer.
			s.lookSoon()
			time.Sleep(250 * time.Millisecond) // Changes that come together need one look.
		case time.Since(began) < time.Second:
			time.Sleep(time.Second)
		}
		failed = 0
	}
}

func (s *server) askLine(seen string) (a *app, l *line, got online, err error) {
	if a, err = load(true); err == nil {
		l, err = a.line()
	}
	if err == nil && l != nil {
		got, err = l.list(seen)
		// Another computer said yes, and only the proof is missing.
		if refusedAs(err, pact.Asks) && l.prove(time.Now()) == nil {
			got, err = l.list(seen)
		}
	}
	return a, l, got, err
}

// whose asks the line who has a key. Everyone who signs in shows theirs, so nobody has to publish it.
func (l *line) whose(key string) (Account, error) {
	var got Account
	err := l.tell("/line/who", map[string]string{"key": key}, &got)
	if got = got.named(); err == nil && got.ID == 0 {
		err = errNotFound
	}
	return got, err
}
