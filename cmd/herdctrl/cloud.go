package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"herdctrl/internal/check"
	"herdctrl/internal/pact"
	"herdctrl/internal/watch"
)

// cloudAddress is where people can get a machine that stands in for this computer while it is off. While it is empty,
// the app does not mention a cloud. herdctrl talks to it only after the person signed in there. scripts/site.sh sets it for
// the downloads of a site.
var cloudAddress = ""

// cloudSigner is the public half of the key with which the cloud's keeper signs for each machine. The site does not have
// the other half, so whoever breaks into it cannot pass off a machine of their own as mine.
var cloudSigner = ""

// set is a variable of the environment, also when that is empty, or else the usual.
func set(name, usual string) string {
	if v, ok := os.LookupEnv(name); ok {
		return v
	}
	return usual
}

func cloudAt() string {
	return strings.TrimSuffix(set("HERDCTRL_CLOUD", cloudAddress), "/")
}

// machineKey is where my identity goes. Whose machine it is on GitHub is signed too, because everyone there has one.
type machineKey struct {
	Key       []byte
	Account   int64
	Signature []byte
}

func (m machineKey) signed() bool {
	signer, err := base64.StdEncoding.DecodeString(set("HERDCTRL_CLOUD_SIGNER", cloudSigner))
	return err == nil && len(signer) == ed25519.PublicKeySize &&
		ed25519.Verify(signer, pact.MachineText(m.Account, m.Key), m.Signature)
}

// isMine compares the account with the one of the first machine, or with mine as GitHub's gh knows it. Without either,
// it is who the site said that I am, or else the first one that is signed.
func (a *app) isMine(c Cloud, account int64) error {
	mine, name := c.Account, ""
	if mine == 0 {
		me, err := ghUser()
		if err != nil && !errors.Is(err, errNoGh) {
			return err
		}
		if mine, name = me.ID, me.Login; mine == 0 {
			mine, name = a.github.ID, a.github.Login
		}
	}
	switch {
	case mine == 0 || mine == account:
		return nil
	case name != "":
		return sorryf("herdctrl.com is linked with another GitHub account than %s, who is signed in on this computer. Unlink it, and sign in there as %s", name, name)
	}
	return sorry("herdctrl.com offered the cloud machine of another person, so your key stayed here")
}

// Cloud is my side of the link, in cloud.json.
type Cloud struct {
	URL, Session string
	Sent         string // the digest of what I last tried to send
	At           time.Time
	Ready        bool   // the machine has it
	Problem      string // when Ready, some projects cannot use the cloud yet
	Plans        []CloudPlan
	Helping      []string // who may use them while this computer is off
	Account      int64    `json:",omitempty"` // on GitHub, whose machine has my key
	Key          string   `json:",omitempty"` // of that machine. No other one gets mine without my yes
	New          string   `json:",omitempty"` // of another machine, which waits for that yes
	Companies    []Firm   `json:",omitempty"` // that I work for
	Open         []string `json:",omitempty"` // the parts that the site has, such as company and oss
	Spaces       []Space  `json:",omitempty"` // that I have on the site alone
	Told         string   `json:",omitempty"` // the digest of what the site last heard about my plans
	Asked        time.Time
	Machine      bool   `json:",omitempty"` // this is my machine itself. It uses the line, and never changes the link
	Asks         bool   `json:",omitempty"` // this computer waits until another one of mine says yes
	Was          string `json:",omitempty"` // the session before, which a new link takes the place of
	Anew         bool   `json:",omitempty"` // this computer has a new key, and the cloud has yet to hear that my others are out
	Computer     string `json:",omitempty"` // the public name of this one there
}

// CloudPlan is a plan of mine that I linked there. Company is whose it is, when it is not my own.
type CloudPlan struct {
	Agent, Plan, Company string
	Personal, SignedIn   bool
	Rests                check.Rest `json:",omitempty"` // what its provider said against it there
	Busy                 bool       `json:",omitempty"` // the machine works with it now
}

// Space is a group or an open source project of mine that only the site knows. The app shows it and leads there.
type Space struct {
	Group  string `json:",omitempty"`
	Repo   string `json:",omitempty"`
	People int    `json:",omitempty"` // in a group, me too
	Mine   bool   `json:",omitempty"` // I look after it
	Gives  bool   `json:",omitempty"` // it gets something from me
}

// CloudView is what the app shows. It is missing while there is no cloud.
type CloudView struct {
	Linked, Ready bool // Ready once the machine has everything
	Asks          bool `json:",omitempty"`
	Problem       string
	New           bool          `json:",omitempty"` // the machine is another one than before, and waits for my yes
	Ran           *watch.Report `json:",omitempty"` // what ran on the machine. It is missing while I have none
	Dashboard     string        // where to change it
	Open          []string      `json:",omitempty"`
	Spaces        []Space       `json:",omitempty"`
	Plans         []CloudPlan
	Helping       []string
}

const (
	cloudAgain = time.Hour          // after a problem. Trying wakes the machine
	cloudFresh = 7 * 24 * time.Hour // then the machine gets everything again
	rulesFresh = 10 * time.Minute   // then the site is asked again what my companies allow
)

// errNew stops my key. Whoever controls the server can make a machine of their own and say that mine is lost.
var errNew = sorry("your cloud machine is a new one. With your key it can open your tasks. Link it only if yours was lost and you signed in to your plans again")

var errUnlinked = sorry("herdctrl.com no longer knows this computer. Sign in again, or link it with a new code")

var (
	errAway   = sorry("herdctrl.com can't be reached. Check your internet connection, or try again in a few minutes") // Nothing got there, unless it is one of the next two.
	errCut    = sorryAs(errAway, "the answer of herdctrl.com broke off. Look whether it went through before you try again")
	errSilent = sorryAs(errAway, "herdctrl.com gives no answer. Look whether it went through before you try again")
)

// cloudBusy is held by whoever changes the link, so that an unlink never overtakes a key on its way.
var cloudBusy sync.Mutex

var errCloudBusy = sorry("herdctrl is still busy with herdctrl.com. Try again in a minute")

// cloud is my link. One to another site than this herdctrl is from counts as none, so whoever used the site for testing signs in
// at the real one. That site never hears the session of the other.
func (a *app) cloud() (c Cloud, err error) {
	err = a.read(cloudFile, &c)
	if at := cloudAt(); at != "" && c.URL != "" && c.URL != at && !c.Machine {
		return Cloud{}, err
	}
	return c, err
}

// works says whether this is the link of a computer of mine that has nothing left to settle with my others.
func (c Cloud) works() bool { return c.Session != "" && !c.Machine && !c.Asks && !c.Anew }

func (a *app) cloudView() *CloudView {
	c, err := a.cloud()
	if err != nil || c.Machine || c.Session == "" && cloudAt() == "" {
		return nil
	}
	v := &CloudView{Linked: c.Session != "", Asks: c.Asks, Ready: c.Ready, Problem: clean(c.Problem), New: c.New != "", Ran: a.ran(c, time.Now())}
	if !v.Linked {
		return v
	}
	if c.Anew {
		v.Problem = "herdctrl.com has yet to hear that you started over here. This computer tells it as soon as it can be reached"
	}
	v.Dashboard, v.Open = c.URL+"/app", c.Open
	for _, p := range c.Plans {
		p.Agent, p.Plan, p.Company = clean(p.Agent), clean(p.Plan), clean(p.Company)
		v.Plans = append(v.Plans, p)
	}
	for _, s := range c.Spaces {
		s.Group, s.Repo = clean(s.Group), clean(s.Repo)
		v.Spaces = append(v.Spaces, s)
	}
	for _, name := range c.Helping {
		v.Helping = append(v.Helping, clean(name))
	}
	return v
}

// direct follows no redirect, because whoever it leads to would get the session.
var direct = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// refusal is an answer of the cloud that is a no, with a word for herdctrl and a text for the person.
type refusal struct {
	status     int
	code, text string
}

func (r refusal) Error() string {
	return cmp.Or(r.text, fmt.Sprintf("herdctrl.com answered %d %s", r.status, http.StatusText(r.status)))
}

func refusedAs(err error, code string) bool {
	var no refusal
	return errors.As(err, &no) && no.code == code
}

// moving is a reader that says each time that it is used.
type moving struct {
	io.Reader
	moves func()
}

func (a moving) Read(into []byte) (int, error) {
	a.moves()
	return a.Reader.Read(into)
}

// request gives up when nothing moves for as long as silence, and in any case after limit.
func (c Cloud) request(method, path string, body any, most int64, silence, limit time.Duration) ([]byte, error) {
	var data []byte
	if body != nil {
		var err error
		if data, err = json.Marshal(body); err != nil {
			return nil, err
		}
	}
	ctx, stop := context.WithTimeout(context.Background(), limit)
	defer stop()
	still := time.AfterFunc(silence, stop)
	defer still.Stop()
	moves := func() { still.Reset(silence) }
	q, err := http.NewRequestWithContext(ctx, method, c.URL+path, nil)
	if err != nil {
		return nil, err
	}
	if body != nil {
		q.Body, q.ContentLength = io.NopCloser(moving{bytes.NewReader(data), moves}), int64(len(data))
	}
	q.Header.Set("User-Agent", "herdctrl/"+version+" ("+runtime.GOOS+")")
	if c.Session != "" {
		q.Header.Set("Authorization", "Bearer "+c.Session)
	}
	r, err := direct.Do(q)
	var answer []byte
	if err == nil {
		defer r.Body.Close()
		answer, err = io.ReadAll(io.LimitReader(moving{r.Body, moves}, most+1))
	}
	var dial *net.OpError
	switch {
	case err != nil && ctx.Err() != nil:
		return nil, errSilent
	case errors.As(err, &dial) && dial.Op == "dial":
		return nil, errAway
	case err != nil:
		return nil, errCut
	case r.StatusCode == http.StatusUnauthorized:
		return nil, errUnlinked
	case r.StatusCode != http.StatusOK:
		var e struct{ Error, Code string }
		if json.Unmarshal(answer, &e) != nil || e.Error == "" {
			e.Error = ""
		}
		return nil, refusal{r.StatusCode, e.Code, shorten(clean(e.Error), 300)}
	case int64(len(answer)) > most:
		return nil, errTooLarge
	}
	return answer, nil
}

const mostSmall = 1 << 20 // of an answer that is only a few words

// post tells the line something small. Into gets the answer, unless it is nil.
func (c Cloud) post(path string, body, into any) error {
	answer, err := c.request("POST", path, body, mostSmall, remoteLimit, lineLimit)
	if err == nil && into != nil {
		err = understand(answer, into)
	}
	return err
}

func (c Cloud) call(method, path string, body, into any) error {
	patient := every("HERDCTRL_CLOUD_WAITS", 10*time.Minute) // The machine may have to be made first.
	answer, err := c.request(method, path, body, mostSmall, patient, patient)
	if err != nil {
		return err
	}
	return understand(answer, into)
}

// holdCloud locks cloudBusy, which a look in the background usually lets go of in a moment.
func holdCloud() bool {
	for range 40 {
		if cloudBusy.TryLock() {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return false
}

// linkCloud turns the code that the cloud's site shows into a link. The next look does the rest.
func (a *app) linkCloud(code string) error {
	if !holdCloud() {
		return errCloudBusy
	}
	defer cloudBusy.Unlock()
	had, err := a.cloud()
	if err != nil || had.Machine {
		return errors.Join(err, sorry("this is a cloud machine itself"))
	}
	c := Cloud{URL: cloudAt(), Key: had.Key}
	if c.URL == "" {
		return sorry("this herdctrl has no website to link with")
	}
	in := map[string]string{"code": strings.TrimSpace(code)}
	if was := cmp.Or(had.Session, had.Was); was != "" && (had.URL == "" || had.URL == c.URL) { // Another site must not get it.
		in["was"] = was
	}
	var got struct {
		Session string
		Asks    bool
	}
	if err := c.call("POST", "/api/trade", in, &got); err != nil {
		return as(check.Link, err)
	}
	c.Session, c.Asks = got.Session, got.Asks
	return a.write(cloudFile, c)
}

// unlinkCloud deletes my key from the machine, and then the link. While I have another computer, only this one goes.
func (a *app) unlinkCloud() error {
	c, err := a.cloud()
	if err != nil || c.Session == "" || c.Machine {
		return err
	}
	if !holdCloud() {
		return errCloudBusy
	}
	defer cloudBusy.Unlock()
	var ok any
	others := c.Asks
	if !others {
		has, _ := a.whoIsWho(true)
		others = has.several()
	}
	if !others {
		err = c.call("POST", "/api/cloud/unlink", struct{}{}, &ok)
	}
	if err == nil {
		err = c.call("POST", "/api/me/leave", struct{}{}, &ok)
	}
	if err != nil && !errors.Is(err, errUnlinked) {
		return err
	}
	return errors.Join(os.RemoveAll(filepath.Join(a.home, machineFile)), os.Remove(filepath.Join(a.home, cloudFile)))
}

// retryCloud forgets that something went wrong, because the person says that they fixed it. With yes, they also say that
// the new machine which they were asked about is theirs.
func (a *app) retryCloud(yes bool) error {
	if !holdCloud() {
		return errCloudBusy
	}
	defer cloudBusy.Unlock()
	c, err := a.cloud()
	if err != nil || c.Session == "" || c.Machine {
		return err
	}
	if yes && c.New != "" {
		c.Key = c.New
	}
	c.Sent, c.Problem, c.New = "", "", "" // The next look sends everything again.
	return a.write(cloudFile, c)
}

// syncCloud sends what makes me myself to my machine, when it changed. It is sealed for a key that was made there. The
// site itself learns only which projects I have on GitHub. Without merged, what is here may be older than what my other
// computers sent, so the machine gets nothing.
func (a *app) syncCloud(projects []Project, merged bool, now time.Time) error {
	if c, err := a.cloud(); err != nil || !c.works() || !merged && c.Sent != "" { // Nothing may hold up a first link.
		return err
	}
	if !cloudBusy.TryLock() {
		return nil // The next look sends what changed since.
	}
	defer cloudBusy.Unlock()
	c, err := a.cloud()
	if err != nil || !c.works() {
		return err
	}
	files, all := map[string][]byte{}, sha256.New()
	for _, name := range pact.IdentityFiles {
		data, err := os.ReadFile(filepath.Join(a.home, name))
		if errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return err
		}
		files[name] = data
		fmt.Fprintf(all, "%s %d\n%s", name, len(data), data)
	}
	repos := []string{}
	for _, p := range projects {
		if p.Host == onGitHub {
			repos = append(repos, p.Owner+"/"+p.Repo)
			fmt.Fprintln(all, p.Owner, p.Repo)
		}
	}
	knows, err := a.knows()
	if err != nil {
		return err
	}
	if knows.Version > 0 { // It is not in the sum, because most of what changes there is not for the machine.
		files["version"] = []byte(strconv.FormatInt(knows.Version, 10))
	}
	sum, wait := hex.EncodeToString(all.Sum(nil)), cloudFresh
	if c.Problem != "" {
		wait = cloudAgain
	}
	l, err := a.line()
	if l == nil {
		return err
	}
	had := c
	l.shown(&c)
	lost := c.Ready && l.relinks(now.Sub(c.At)) // My machine is a new one, or I signed in to my first plan there.
	if !merged {                                // The cloud shows what my computers share only once this one is linked.
		if c.send(a, l, nil, repos, "", now); c.Ready {
			c.Ready = false
		}
	} else if lost || c.Sent != sum || now.Sub(c.At) >= wait {
		c.send(a, l, files, repos, sum, now)
	}
	if reflect.DeepEqual(c, had) {
		return nil
	}
	return a.write(cloudFile, c)
}

// changeCloud changes what is known about my link, while it is still the one with this session. Whoever holds cloudBusy
// already writes it down itself.
func (a *app) changeCloud(session string, change func(*Cloud)) error {
	cloudBusy.Lock()
	defer cloudBusy.Unlock()
	c, err := a.cloud()
	if err != nil || c.Session != session || c.Machine {
		return err
	}
	had := c
	if change(&c); reflect.DeepEqual(c, had) {
		return nil
	}
	return a.write(cloudFile, c)
}

func (a *app) lostCloud(session string) error {
	return a.changeCloud(session, func(c *Cloud) { *c = c.lost() })
}

// lost is what stays of a link that the cloud no longer knows.
func (c Cloud) lost() Cloud {
	return Cloud{URL: c.URL, Problem: inWords(errUnlinked), Key: c.Key, Was: c.Session}
}

// mustAsk writes down that this computer needs the yes of another one of mine first.
func (a *app) mustAsk(session string) error {
	return a.changeCloud(session, func(c *Cloud) { c.Asks = true })
}

// send writes down how it went. When the cloud cannot be reached, the next look tries again.
func (c *Cloud) send(a *app, l *line, files map[string][]byte, repos []string, sum string, now time.Time) {
	some, err := c.hand(a, l, files, repos)
	switch {
	case errors.Is(err, errSilent) && !c.Ready: // The first time, the machine is made while it waits.
		c.Problem = "linking takes longer than usual. This computer tries again by itself"
		if len(c.Plans) > 0 {
			c.Problem = "your cloud machine takes longer than usual to start. This computer tries again by itself, and until then nobody can use your plans there"
		}
	case errors.Is(err, errAway):
	case errors.Is(err, errUnlinked):
		*c = c.lost()
	case refusedAs(err, pact.Asks): // Another computer of mine is there, with another key.
		c.Asks = true
	case err != nil:
		c.Sent, c.At, c.Ready, c.Problem = sum, now, false, explain(a.home, err)
	default:
		c.Sent, c.At, c.Ready, c.Problem = sum, now, true, some
	}
}

// hand also says when some projects cannot use the cloud yet, while the others can.
func (c *Cloud) hand(a *app, l *line, files map[string][]byte, repos []string) (some string, err error) {
	if err := l.known(); err != nil { // The site links only a key that this computer holds.
		return "", err
	}
	var at machineKey
	if err := c.call("GET", "/api/cloud/key", nil, &at); err != nil {
		return "", err
	}
	c.New = ""
	var sealed []byte
	if len(at.Key) > 0 && len(repos) > 0 && files != nil { // Without a plan there I have no machine, and nothing secret leaves this computer.
		if !at.signed() {
			return "", sorry("herdctrl.com could not show that the cloud machine is yours, so your key stayed here")
		}
		if err := a.isMine(*c, at.Account); err != nil {
			return "", err
		}
		if name := keyOf(at.Key); c.Key != "" && c.Key != name {
			c.New = name
			return "", errNew
		}
		text, err := json.Marshal(files)
		if err != nil {
			return "", err
		}
		if sealed, err = pact.SealIdentity(at.Key, text); err != nil {
			return "", err
		}
	}
	var linked []struct{ Repo, Problem string }
	if err := c.call("POST", "/api/cloud/link", map[string]any{"me": keyOf(l.me.public), "sealed": sealed, "repos": repos}, &linked); err != nil {
		return "", err
	}
	if len(sealed) > 0 {
		c.Account, c.Key = at.Account, keyOf(at.Key)
	}
	works := false
	for _, l := range linked {
		if works = works || l.Problem == ""; some == "" && l.Problem != "" {
			some = l.Repo + ": " + l.Problem
		}
	}
	if !works && len(repos) > 0 {
		return "", sorry(cmp.Or(some, "herdctrl.com can open none of your projects"))
	}
	return some, nil
}

// syncCloud follows each look, and holds up nothing.
func (s *server) syncCloud(projects []Project, agents []AgentView) {
	a, err := load(true)
	if err != nil || a.site.Asks || a.site.Anew { // Until then the cloud answers only the question itself.
		return
	}
	merged := true
	if l, _ := a.line(); l != nil {
		has := l.heard()
		held, err := a.holdPeople(has)
		a.notes(err, time.Now())
		news, err := a.syncNote(l, time.Now())
		merged, news = err == nil && (len(has.Computers) > 0 || !a.shares()), news || held
		s.showing.Lock()
		had := s.noteProblem
		s.noteProblem = ""
		if errors.Is(err, errNote) || errors.Is(err, errOld) || errors.Is(err, errNewer) { // Everything else the next look tries again.
			s.noteProblem = explain(a.home, err)
		}
		if s.view.Problem == "" || s.view.Problem == had {
			s.view.Problem = s.noteProblem
		}
		s.showing.Unlock()
		if news {
			if a, err = load(true); err != nil {
				return
			}
			s.lookSoon()
		}
		loans, _ := a.loans()
		a.notes(l.tellHere(a.agentsHere(agents, loans, time.Now()), time.Now()), time.Now())
	}
	_ = a.leaveGitHub(time.Now())
	a.notes(a.syncPlans(time.Now(), false), time.Now())
	a.notes(a.shareRests(a.site), time.Now())
	a.notes(a.syncCloud(projects, merged, time.Now()), time.Now()) // What the person should know is in cloud.json.
	_ = a.lookAtMachine(time.Now())
	s.again()
	a.tell(time.Now()) // Last, so that nothing waits for it.
}

// showKey tells the line at once that my key belongs to who signed in, before any project is linked.
func (a *app) showKey() error {
	c, err := a.cloud()
	if err != nil || c.Asks { // Another computer of mine says who I am.
		return err
	}
	l, err := a.line()
	if err != nil {
		return err
	}
	if err := l.known(); err != nil {
		return err
	}
	var linked any
	if err := c.call("POST", "/api/cloud/link", map[string]any{"me": a.key, "repos": []string{}}, &linked); refusedAs(err, pact.Asks) {
		return a.mustAsk(c.Session)
	} else if err != nil {
		return err
	}
	if known, err := a.knownByLine(); err != nil {
		return err
	} else if !known {
		return sorry("herdctrl.com does not know this computer yet. Try again in a minute")
	}
	return nil
}

// siteSpaces is what the site says about my groups and projects there.
type siteSpaces struct {
	Pools []struct {
		Kind, Name, Repo, State string
		Mine, Pair              bool
		Count                   int
		Pledges                 []struct{}
	}
	Projects []struct {
		Repo, State string
		Mine        bool
	}
}

// spaces are the ones that I am in, look after or give to. Two friends are no group, because People has them already.
func (s siteSpaces) spaces() (all []Space) {
	at := map[string]int{}
	project := func(repo string) *Space {
		i, had := at[strings.ToLower(repo)]
		if !had {
			i = len(all)
			at[strings.ToLower(repo)] = i
			all = append(all, Space{Repo: repo})
		}
		return &all[i]
	}
	for _, p := range s.Pools {
		if p.Kind == "friends" && !p.Pair && p.Name != "" && (p.Mine || p.State == "in") {
			all = append(all, Space{Group: p.Name, People: p.Count, Mine: p.Mine})
		}
	}
	for _, p := range s.Projects {
		if p.Repo != "" && (p.Mine || p.State == "in") {
			project(p.Repo).Mine = p.Mine
		}
	}
	for _, p := range s.Pools {
		if p.Kind == "oss" && p.Repo != "" && len(p.Pledges) > 0 {
			project(p.Repo).Gives = true
		}
	}
	return all
}

// askRules asks the site now what my companies allow.
func (a *app) askRules() error {
	if err := a.syncPlans(time.Now(), true); err != nil {
		return err
	}
	c, err := a.cloud()
	a.site = c
	return err
}

// askAbout asks what my companies allow now, and who this person is on GitHub when the app doesn't know yet. Without an
// answer it stays as it was.
func (a *app) askAbout(p Person) (Person, error) {
	_ = a.askRules()
	if p.GitHub.Login != "" {
		return p, nil
	}
	who, err := a.confirm("", p.Key, true)
	if err != nil {
		return p, nil
	}
	done, err := a.change()
	if err != nil {
		return p, err
	}
	defer done()
	if i := slices.IndexFunc(a.people, func(other Person) bool { return other.Key == p.Key }); i >= 0 {
		a.people[i].GitHub = who
		p = a.people[i]
	}
	return p, a.savePeople()
}

// syncPlans asks the site what my companies allow, and tells it whose plans are on this computer. Names of files, logins and
// usage stay here.
func (a *app) syncPlans(now time.Time, sure bool) error {
	c, err := a.cloud()
	if err != nil || !c.works() {
		return err
	}
	sum := digest(fmt.Appendf(nil, "%v", a.plans))
	if sum == c.Told && now.Sub(c.Asked) < rulesFresh && !sure {
		return nil
	}
	var me struct {
		On        map[string]bool
		Companies []struct {
			Firm
			State string
		}
		Agents []struct{ Agent, Kind, Org, Label string }
		siteSpaces
	}
	if err := c.call("GET", "/api/me", nil, &me); err != nil {
		return err
	}
	firms := []Firm{}
	for _, f := range me.Companies {
		if f.State != "" && f.State != "in" {
			continue
		}
		if !f.Personal {
			var there struct{ People []struct{ Login string } }
			if err := c.call("GET", "/api/company/"+url.PathEscape(strings.ToLower(f.Org)), nil, &there); err != nil {
				return err
			}
			for _, p := range there.People {
				f.People = append(f.People, p.Login)
			}
		}
		firms = append(firms, f.Firm)
	}
	claimed := map[string]string{}
	for _, name := range planNames() {
		p, ok := a.plans[name]
		if !ok || p.Kind == "" || !signsIn(name) { // The site knows no others.
			continue
		}
		org, label := p.Org, ""
		for _, x := range me.Agents {
			if x.Agent != name {
				continue
			}
			if x.Kind == work && p.Kind == personal && !theirs(p.Tier) { // Another login has this name there, on my cloud machine.
				ok, label = false, p.Label
				continue
			}
			if label = x.Label; x.Kind == work && x.Org != "" && x.Org != p.Org { // It stays theirs until I remove it.
				claimed[name], org = x.Org, x.Org
			}
			ok = x.Kind != cmp.Or(p.Kind, work) || x.Org != org // Whether the site has yet to hear of it.
		}
		if !ok && label == p.Label || claimed[name] != "" && label == p.Label {
			continue
		}
		kind := p.Kind
		if claimed[name] != "" {
			kind = work
		}
		err := c.call("POST", "/api/agents/"+name+"/account", map[string]string{"Kind": kind, "Org": org, "Label": p.Label}, new(any))
		if no := (refusal{}); err != nil && (!errors.As(err, &no) || no.status != http.StatusBadRequest) { // After a no, the site goes by what it knows.
			return err
		}
	}
	if len(claimed) > 0 {
		if err := a.setPlans(func(plans map[string]Plan) error {
			for name, org := range claimed {
				p := plans[name]
				p.Kind, p.Org, p.Held = work, org, true
				plans[name] = p
			}
			return nil
		}); err != nil {
			return err
		}
		sum = digest(fmt.Appendf(nil, "%v", a.plans))
	}
	return a.changeCloud(c.Session, func(c *Cloud) {
		c.Companies, c.Told, c.Asked, c.Open, c.Spaces = firms, sum, now, nil, me.spaces()
		for _, part := range slices.Sorted(maps.Keys(me.On)) {
			if me.On[part] {
				c.Open = append(c.Open, part)
			}
		}
	})
}
