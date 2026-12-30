package main

import (
	"cmp"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// An invitation is a link that connects one person to me in one place. They answer in the box
// join-<id> of the project's own remote, sealed to me, so nothing has to be pasted back.

const inviteFor = 7 * 24 * time.Hour

// Invite is kept only by the person who invited.
type Invite struct {
	ID, Place, Project, Label string // Project is where the answer comes, such as github.com/acme/web
	Secret                    []byte // proves that an answer comes from someone who has the link
	State                     string // "open", "used" or "cancelled"
	Made, Expires, Used       time.Time
	Joined, Key               string // the name and key of the person who joined
	GitHub                    string // the account it is for, when it went to the project's remote and not as a link
	Confirmed                 string // the account of who joined, when GitHub confirms their key
}

func (i Invite) open(now time.Time) bool { return i.State == "open" && !now.After(i.Expires) }

// InviteView is an invitation as the app shows it, without its secret. Code is the fingerprint of the key
// that joined, for the person who invited to check with the one they invited.
type InviteView struct {
	ID, Place, Label, State, Joined, Code string // State is also "expired"
	Made, Expires, Used                   time.Time
	GitHub, Confirmed                     string
}

// invitation is what the link carries. The names are short to keep the link short. It names the project and
// not its remote URL, which can hold a password or a command.
type invitation struct {
	ID      string `json:"i"`
	Secret  []byte `json:"s"`
	Place   string `json:"p"`
	Project string `json:"r"`
	Name    string `json:"n"`
	Key     string `json:"k"`
	Expires int64  `json:"e"`
	GitHub  string `json:"g,omitempty"` // my name there, when I signed in
	For     string `json:"f,omitempty"` // the one account that can answer, if it is not for whoever has the link
	Known   bool   `json:"l,omitempty"` // the line knew my key when I made it. An older herdctrl does not look at this
}

// Answer is what the person who joins pushes. It holds their public key, then this, which takes the
// secret of the link to make. Secret is the one that every later box between us takes.
type Answer struct {
	Header
	Name, GitHub string // GitHub is only a claim until it is confirmed
	Secret       []byte
}

// Joining is what a person sees before they accept an invitation. Remote is where to clone the project
// from. Code is the fingerprint of my own key, which the person who invited sees when I join.
type Joining struct {
	Name, Place, Project, Remote, Code string
	GitHub                             string // the account of the person who invited, confirmed
	Checkout                           string // my checkout of the project, or empty
	Expires                            time.Time
	from                               Account
}

var (
	linkIn = regexp.MustCompile(`herdctrl://join/([A-Za-z0-9_-]+)`)
)

// fingerprint is a short form of a key that two people can compare by reading it to each other.
func fingerprint(key string) string {
	h := digest([]byte(key))
	return h[:4] + "-" + h[4:8] + "-" + h[8:12]
}

// invite makes an invitation for a place, and puts my public key on the remote for whoever answers. Without a place,
// it is the owner of the project in dir. With a login, only that GitHub account can answer, and the link goes on the
// remote too.
func (a *app) invite(dir, place, label, login string) (Invite, string, error) {
	inv, r, err := a.newInvite(dir, place, label, login)
	if err != nil {
		return inv, "", err
	}
	link, err := a.offer(r, inv)
	if err != nil {
		return inv, "", errors.Join(err, a.cancelInvite(inv.ID))
	}
	return inv, link, nil
}

// offerOf is the box of an invitation.
func offerOf(id, login string) string {
	if login != "" {
		return "ask-" + id
	}
	return "key-" + id
}

func (a *app) offer(r repo, inv Invite) (string, error) {
	link, err := a.link(inv)
	files := map[string][]byte{"key": a.me.public}
	if err == nil && inv.GitHub != "" {
		files["ask"], err = json.Marshal(asking{link, hashed(inv.GitHub)})
	}
	if err != nil {
		return "", err
	}
	if _, err = r.push(offerOf(inv.ID, inv.GitHub), "", files); err != nil {
		return "", sorryf("your invitation could not go to %s. You need push access there\n%w", inv.Project, err)
	}
	return link, nil
}

// linkAgain gives the link of an open invitation. Its box may be gone, or never have arrived, and comes back.
func (a *app) linkAgain(id string) (string, error) {
	inv, err := a.invitation(id)
	if err != nil {
		return "", err
	}
	link, err := a.link(inv)
	if err != nil {
		return "", err
	}
	top := a.checkoutOf(inv.Project, a.settings.Projects)
	if top == "" {
		return "", sorryf("%s is not among your projects any more. Add it again first", inv.Project)
	}
	r, err := a.checkout(top)
	if err != nil {
		return "", err
	}
	boxes, err := r.boxes(remoteLimit)
	if err != nil || slices.ContainsFunc(slices.Collect(maps.Keys(boxes)), func(name string) bool { return strings.HasSuffix(name, "-"+inv.ID) }) {
		return link, err
	}
	return a.offer(r, inv)
}

// newInvite needs one of my projects in the place, because the answer comes through its remote.
func (a *app) newInvite(dir, place, label, login string) (Invite, repo, error) {
	done, err := a.change()
	if err != nil {
		return Invite{}, repo{}, err
	}
	defer done()
	if !personName.MatchString(a.settings.Name) {
		return Invite{}, repo{}, sorry("choose your name first, with letters, digits, dots, dashes or underscores: herdctrl me <name>")
	}
	if place != "" {
		if place, err = parsePlace(place); err != nil {
			return Invite{}, repo{}, err
		}
	}
	candidates := slices.Clone(a.settings.Projects)
	if dir != "" {
		candidates = append([]string{dir}, candidates...)
	}
	for _, path := range candidates {
		r, err := a.checkout(path)
		if err != nil {
			if path == dir && place == "" {
				return Invite{}, repo{}, err
			}
			continue
		}
		p := r.project()
		if p.key() == "" {
			if path == dir && place == "" {
				return Invite{}, repo{}, sorry("this project's origin is not on a git host such as github.com, so nobody can join you in it")
			}
			continue
		}
		if place == "" {
			place = p.owner()
		}
		if !inPlace(place, p.key()) {
			continue
		}
		secret := make([]byte, 32)
		_, _ = rand.Read(secret)
		now := time.Now()
		inv := Invite{ID: random()[:16], Place: place, Project: p.key(), Label: shortened(label),
			Secret: secret, State: "open", Made: now, Expires: now.Add(inviteFor), GitHub: login}
		if !slices.Contains(a.settings.Projects, r.top) { // The answer is found only in a project that herdctrl looks at.
			if err := a.addProject(r.top); err != nil {
				return Invite{}, repo{}, err
			}
		}
		return inv, r, a.write(record(invitesDir, inv.ID), inv)
	}
	return Invite{}, repo{}, sorryf("none of your projects is in %s. Add one first, because the answer comes through its remote", place)
}

// shortened makes a name that someone typed, or that git has, fit to show.
func shortened(name string) string {
	runes := []rune(strings.TrimSpace(clean(name)))
	return string(runes[:min(len(runes), 60)])
}

func (a *app) invites() ([]Invite, error) {
	list, err := readAll[Invite](a, invitesDir)
	slices.SortFunc(list, func(x, y Invite) int { return y.Made.Compare(x.Made) })
	return list, err
}

func (a *app) invitation(id string) (Invite, error) {
	var inv Invite
	if !taskName.MatchString(id) {
		return inv, sorryf("%q is not an invitation", id)
	}
	err := a.read(record(invitesDir, id), &inv)
	if err == nil && inv.ID != id {
		err = sorryf("you made no invitation %s", id)
	}
	return inv, err
}

// shownInvites lists the invitations that are still open, and the ones used in the last week.
func (a *app) shownInvites(now time.Time) []InviteView {
	list, _ := a.invites()
	var out []InviteView
	for _, inv := range list {
		v := InviteView{inv.ID, inv.Place, inv.Label, inv.State, inv.Joined, "", inv.Made, inv.Expires, inv.Used, inv.GitHub, inv.Confirmed}
		if inv.Key != "" {
			v.Code = fingerprint(inv.Key)
		}
		if v.State == "open" && !inv.open(now) {
			v.State = "expired"
		}
		if v.State == "open" || v.State == "expired" && now.Sub(inv.Expires) < inviteFor || v.State == "used" && now.Sub(inv.Used) < inviteFor {
			out = append(out, v)
		}
	}
	return out
}

func (a *app) link(inv Invite) (string, error) {
	if !inv.open(time.Now()) {
		return "", sorry("this invitation is no longer open. Make a new one")
	}
	login := a.github.Login
	if a.github.Gist == "" && inv.GitHub == "" { // Whoever gets this link may be unable to check it.
		login = ""
	}
	data, err := json.Marshal(invitation{inv.ID, inv.Secret, inv.Place, inv.Project, a.settings.Name, a.key, inv.Expires.Unix(), login, inv.GitHub, a.github.ID != 0 && a.site.works()})
	return "herdctrl://join/" + base64.RawURLEncoding.EncodeToString(data), err
}

func (a *app) cancelInvite(id string) error {
	done, err := a.change()
	if err != nil {
		return err
	}
	defer done()
	inv, err := a.invitation(id)
	if err != nil {
		return err
	}
	if inv.State != "open" {
		return nil
	}
	inv.State = "cancelled"
	return a.write(record(invitesDir, id), inv)
}

// parseLink finds an invitation in text that was pasted, with whatever came around it.
func parseLink(text string) (invitation, error) {
	var l invitation
	m := linkIn.FindStringSubmatch(text)
	if m == nil {
		return l, sorry("this is not a herdctrl invitation. It starts with herdctrl://join/")
	}
	data, err := base64.RawURLEncoding.DecodeString(m[1])
	if err == nil {
		err = json.Unmarshal(data, &l)
	}
	var p Project
	p.identify("https://" + l.Project)
	place, placeErr := parsePlace(l.Place)
	if err != nil || !taskName.MatchString(l.ID) || len(l.Secret) != 32 || !personName.MatchString(l.Name) || !isKey(l.Key) ||
		placeErr != nil || place != l.Place || p.key() != l.Project || !inPlace(l.Place, p.key()) {
		return invitation{}, sorry("this invitation is incomplete or damaged. Copy the whole link, or ask for a new one")
	}
	return l, nil
}

// preview reads an invitation and finds my checkout of its project: in dir, or among the projects I added.
func (a *app) preview(text, dir string) (Joining, invitation, error) {
	l, err := parseLink(text)
	if err != nil {
		return Joining{}, l, err
	}
	j := Joining{Name: l.Name, Place: l.Place, Project: l.Project, Remote: "https://" + l.Project, Code: fingerprint(a.key),
		Expires: time.Unix(l.Expires, 0)}
	if l.Key == a.key {
		return j, l, sorry("this is your own invitation. Send it to the person you invite")
	}
	if time.Now().After(j.Expires) {
		return j, l, sorryf("this invitation ended on %s. Ask %s for a new one", when(j.Expires), l.Name)
	}
	if j.from, err = a.confirm(l.GitHub, l.Key, true); l.GitHub != "" && errors.Is(err, errNotFound) {
		return j, l, sorryf("this says it comes from %s on GitHub, but GitHub does not confirm it. Do not accept it", shortened(l.GitHub))
	} else if l.GitHub != "" && err != nil {
		return j, l, err
	}
	if line, _ := a.line(); line != nil && l.Known && j.from.ID == 0 {
		if _, err := line.whose(l.Key); errors.Is(err, errNotFound) { // They signed out, or their computer was stolen and this link is still in a chat.
			return j, l, sorryf("nobody can confirm any more that this invitation is from %s. Ask them for a new one", l.Name)
		}
	}
	i := slices.IndexFunc(a.people, func(p Person) bool { return p.Key == l.Key })
	// Keys are public, and a link does not prove that whoever made it holds the key in it. So it cannot give the account of
	// someone I already know to another person.
	if i >= 0 && j.from.ID != 0 && a.people[i].GitHub.ID != 0 && a.people[i].GitHub.ID != j.from.ID {
		return j, l, sorryf("this says it comes from %s on GitHub, but its key is the one of %s. Do not accept it", j.from.Login, a.people[i].Name)
	}
	if i >= 0 && len(a.maybe(a.people[i])) > 0 && a.over(l.Key, j.from) {
		return j, l, a.stopped(a.people[i])
	} else if a.over(l.Key, j.from) {
		return j, l, sorryf("this comes from an old key of %s. Ask them to invite you from the computer they use now, or to sign out of GitHub in herdctrl on this one and in again", cmp.Or(j.from.Login, l.Name))
	}
	if i >= 0 && j.from.ID != 0 {
		j.from = a.people[i].GitHub
	}
	j.GitHub = j.from.Login
	candidates := slices.Clone(a.settings.Projects)
	if dir != "" {
		candidates = append([]string{dir}, candidates...)
	}
	if j.Checkout = a.checkoutOf(j.Project, candidates); j.Checkout == "" {
		var recent []string
		for _, p := range a.suggest() {
			recent = append(recent, p.Path)
		}
		j.Checkout = a.checkoutOf(j.Project, recent)
	}
	return j, l, nil
}

func (a *app) checkoutOf(project string, paths []string) string {
	for _, path := range paths {
		if r, err := a.checkout(path); err == nil && r.project().key() == project {
			return r.top
		}
	}
	return ""
}

// join accepts an invitation: it connects the person who invited me, and pushes my sealed answer to the
// project's remote, where their herdctrl finds it.
func (a *app) join(text, dir string) (string, error) {
	j, l, err := a.preview(text, dir)
	if err != nil {
		return "", err
	}
	if j.Checkout == "" {
		return "", sorryf("you have no checkout of %s that herdctrl knows. Clone it first, with push access: git clone %s\nThen add it to herdctrl, or run herdctrl join in it", j.Project, j.Remote)
	}
	if !personName.MatchString(a.settings.Name) {
		return "", sorry("choose your name first, with letters, digits, dots, dashes or underscores: herdctrl me <name>")
	}
	if !a.yes && j.GitHub != "" {
		fmt.Printf("GitHub confirms that %s is %s there.\n", j.Name, j.GitHub)
	}
	if !a.yes {
		fmt.Printf("%s invites you to work together in %s.\nYour checkout: %s\nYou send each other tasks only in projects there.\nYour code is %s. %s sees the code of whoever joins.\n",
			j.Name, j.Place, j.Checkout, j.Code, j.Name)
	}
	if !a.ask("Join "+j.Name+"?", nil) {
		return "Nothing changed.", nil
	}
	if l.For != "" && a.github.Login != "" && a.github.Gist == "" { // An older herdctrl looks for my key on GitHub.
		if _, err := a.confirm("", l.Key, false); errors.Is(err, errNotFound) {
			return "", sorryf("the herdctrl of %s is an older one, so it can't check that it is you. Ask them to update it, or to send you an invitation link", l.Name)
		}
	}
	r, err := a.checkout(j.Checkout)
	if err != nil {
		return "", err
	}
	public, err := a.keyFor(r, l)
	if err != nil {
		return "", err
	}
	// It is kept before the answer goes, because they can use it as soon as they have the answer.
	secret, err := a.agree(l.Key, public)
	if err != nil {
		return "", err
	}
	said, err := json.Marshal(Answer{Header{Kind: "join", ID: l.ID, From: a.key, To: l.Key, Sent: time.Now()}, a.settings.Name, a.github.Login, secret})
	if err != nil {
		return "", err
	}
	box, err := a.me.seal(said, public, l.Secret)
	if err != nil {
		return "", err
	}
	if _, err := r.push("join-"+l.ID, "", map[string][]byte{"answer": slices.Concat(a.me.public, box)}); err != nil {
		return "", sorryf("your answer could not go to the remote. You need push access to %s\n%w", j.Project, err)
	}
	done, err := a.change()
	if err != nil {
		return "", err
	}
	defer done()
	name, err := a.welcome(l.Name, l.Key, l.Place, j.from, time.Now())
	if err != nil {
		return "", err
	}
	if !slices.Contains(a.settings.Projects, r.top) {
		if err := a.addProject(r.top); err != nil {
			return "", err
		}
	}
	if i := slices.IndexFunc(a.people, func(p Person) bool { return slices.Contains(p.Same, l.Key) }); i >= 0 {
		old := a.people[i].Name
		return fmt.Sprintf("You joined %s in %s, and you know %s already. Your code is %s. Ask %s, not over herdctrl, whether they have a new computer and see that code.\nIf so: herdctrl same %s %s\nIf they are two people: herdctrl same %s %s no\nUntil then no task goes to %s or comes from them.",
			name, l.Place, old, j.Code, old, name, old, name, old, old), nil
	}
	if a.github.Login != "" && strings.EqualFold(l.For, a.github.Login) {
		return "You and " + name + " now work together", nil
	}
	return fmt.Sprintf("You joined %s in %s. Their herdctrl connects you when it next looks, within a few minutes.\nYour code is %s. Ask %s whether it is the code they see. If it is not, someone else answered first.",
		name, l.Place, j.Code, name), nil
}

// keyFor reads the public key of the person who invited me. The link names it, so nobody can put another one there.
func (a *app) keyFor(r repo, l invitation) ([]byte, error) {
	answer, offer := "join-"+l.ID, offerOf(l.ID, l.For)
	boxes, err := r.boxes(remoteLimit)
	if err != nil {
		return nil, err
	}
	if boxes[answer] != "" {
		return nil, sorryf("someone already answered this invitation. If it was not you, tell %s now, because someone else has the link. If it was you, %s's herdctrl connects you when it next looks", l.Name, l.Name)
	}
	if boxes[offer] == "" {
		return nil, sorryf("this invitation was used or cancelled. Ask %s for a new one", l.Name)
	}
	if err := r.fetchBoxes(map[string]string{offer: boxes[offer]}); err != nil {
		return nil, err
	}
	var public []byte
	if err := r.blobs([]string{boxes[offer] + ":key"}, smallBox, func(_ string, data []byte) { public = data }); err != nil {
		return nil, err
	}
	if keyOf(public) != l.Key {
		return nil, sorryf("someone changed this invitation on the remote. Ask %s for a new one", l.Name)
	}
	return public, nil
}

// agree gives the secret between someone and me. One that we have already stays, because they may use it now.
func (a *app) agree(key string, public []byte) ([]byte, error) {
	done, err := a.change()
	if err != nil {
		return nil, err
	}
	defer done()
	if had := a.peers[key].Secrets; len(had) > 0 {
		return had[len(had)-1], nil
	}
	secret := newSecret()
	return secret, a.meet(key, public, secret)
}

// over says whether this key is known to be replaced: its account has a newer one, or someone I know has another one now.
// Whoever has their old computer could use it, so it connects nobody. Only their account can say that it counts again.
func (a *app) over(key string, who Account) bool {
	return who.Old || slices.ContainsFunc(a.people, func(p Person) bool {
		return (p.Key == key && a.held(p) || slices.Contains(p.Before, key)) && (who.ID == 0 || who.ID != p.GitHub.ID)
	})
}

// welcome connects a person for a place. A key that is already here is the same person, so they get the
// place under the name they have. So is a new key of the same GitHub account, from their new computer. A new
// person whose name someone else has here gets a number after it. Made is when the invitation was made, or accepted by me.
func (a *app) welcome(name, key, place string, who Account, made time.Time) (string, error) {
	i := slices.IndexFunc(a.people, func(p Person) bool { return p.Key == key })
	if i < 0 && who.ID != 0 {
		if i = slices.IndexFunc(a.people, func(p Person) bool { return p.GitHub.ID == who.ID }); i >= 0 {
			if err := a.renewKey(&a.people[i], key); err != nil {
				return "", err
			}
		}
	}
	if i < 0 {
		for n, p := range a.people { // Perhaps they lost their computer, and their old key is still good here.
			if (alsoCalled(p.Name, name) || p.Held == key) && (who.ID == 0 || p.GitHub.ID == 0) {
				a.people[n].Same = append(slices.Clone(p.Same), key)
			}
		}
		name = freeName(name, a.people)
		a.people = append(a.people, Person{Name: name, Key: key, Rule: Rule{}.filled()})
		i = len(a.people) - 1
	}
	if !a.over(key, who) {
		a.people[i].Held, a.people[i].Same = "", nil
	}
	if made.After(a.people[i].Met) {
		a.people[i].Met = made.UTC()
	}
	if !slices.Contains(a.people[i].Places, place) {
		a.people[i].Places = append(a.people[i].Places, place)
	}
	if who.ID != 0 {
		a.people[i].GitHub = who
	}
	return a.people[i].Name, a.savePeople()
}

// renewKey gives someone I know the key of their new computer.
func (a *app) renewKey(p *Person, key string) error {
	if err := a.moveLoans(p.Key, key); err != nil {
		return err
	}
	for i, o := range a.people {
		a.people[i].Same = some(o.Same, func(had string) bool { return had != p.Key && had != key })
		if len(a.people[i].Same) < len(o.Same) {
			a.people[i].Same = append(a.people[i].Same, key)
		}
	}
	p.Before = append(slices.DeleteFunc(slices.Clone(p.Before), func(had string) bool { return had == key }), p.Key)
	p.Key, p.Held, p.Same = key, "", nil
	return nil
}

// alsoCalled says whether someone who calls themselves offered would have this name here, perhaps with a number after it.
func alsoCalled(name, offered string) bool {
	i := max(0, strings.LastIndexByte(name, '-'))
	_, err := strconv.Atoi(strings.TrimPrefix(name[i:], "-"))
	return strings.EqualFold(name, offered) || err == nil && strings.EqualFold(name[:i], strings.TrimRight(offered[:min(len(offered), 36)], "-"))
}

// maybe are the people who came later and may be this one on a new computer, as long as I have not said.
func (a *app) maybe(p Person) []Person {
	return slices.DeleteFunc(slices.Clone(a.people), func(o Person) bool { return o.Key == p.Key || !slices.Contains(p.Same, o.Key) })
}

// samePerson is my answer whether later is the one with this name on a new computer. Then the new key takes the place of the
// old one, and the name and the rules stay. Otherwise I work with both.
func (a *app) samePerson(name, later string, yes bool) error {
	done, err := a.change()
	if err != nil {
		return err
	}
	defer done()
	i := slices.IndexFunc(a.people, func(p Person) bool { return p.Name == name })
	n := slices.IndexFunc(a.people, func(p Person) bool { return p.Name == later })
	if i < 0 || n < 0 || i == n || !slices.Contains(a.people[i].Same, a.people[n].Key) {
		return sorryf("herdctrl does not ask whether %s is %s", shortened(later), shortened(name))
	}
	p, now := &a.people[i], a.people[n]
	if !yes {
		p.Same = slices.DeleteFunc(slices.Clone(p.Same), func(key string) bool { return key == now.Key })
		return a.savePeople()
	}
	// The other questions stay open. Someone who came between the two has an older key than the one that now counts, so from
	// here on they are the one who may have a new computer.
	others := slices.Concat(p.Same, now.Same)
	for i, o := range a.people {
		if slices.Contains(others, o.Key) && slices.Contains(o.Same, now.Key) {
			others = slices.DeleteFunc(others, func(key string) bool { return key == o.Key })
		} else if !slices.Contains(o.Same, p.Key) {
			a.people[i].Same = some(o.Same, func(key string) bool { return key != now.Key })
		}
	}
	if err := a.renewKey(p, now.Key); err != nil {
		return err
	}
	p.Same = some(others, func(key string) bool { return key != now.Key })
	p.Before = some(slices.Concat(p.Before, now.Before), func(key string) bool { return key != now.Key })
	p.Held, p.Met, p.Places = now.Held, now.Met, some(slices.Concat(p.Places, now.Places), nil)
	if now.GitHub.ID != 0 {
		p.GitHub = now.GitHub
	}
	for i, g := range a.settings.Groups {
		if at := slices.Index(g.People, later); at >= 0 {
			g.People[at] = name
			a.settings.Groups[i].People = some(g.People, nil)
		}
	}
	a.people = slices.Delete(a.people, n, n+1)
	return errors.Join(a.savePeople(), a.saveSettings())
}

// removePerson ends the connection with someone on all my computers, and leaves no invitation that would bring them back.
func (a *app) removePerson(name string) error {
	done, err := a.change()
	if err != nil {
		return err
	}
	defer done()
	if p, unknown := a.person(name); unknown == nil {
		invites, err := a.invites()
		if err != nil {
			return err
		}
		for _, inv := range invites {
			if inv.State == "used" && inv.Joined == p.Name { // Or it would still say that they joined.
				inv.State = "cancelled"
				err = a.write(record(invitesDir, inv.ID), inv)
			} else if p.GitHub.Login != "" && strings.EqualFold(inv.GitHub, p.GitHub.Login) { // Or an open one would bring them back.
				err = a.cancelInvite(inv.ID)
			}
			if err != nil {
				return err
			}
		}
	}
	for _, p := range a.people {
		if p.Name == name {
			a.removed = append(slices.DeleteFunc(a.removed, func(g Gone) bool { return g.Key == p.Key }), Gone{p.Key, p.GitHub.ID, time.Now().UTC()})
		}
	}
	a.people = slices.DeleteFunc(a.people, func(p Person) bool { return p.Name == name })
	if err := errors.Join(a.write(removedFile, a.removed), a.savePeople()); err != nil {
		return err
	}
	for i, g := range a.settings.Groups { // or the next person with this name would be in them
		a.settings.Groups[i].People = slices.DeleteFunc(g.People, func(other string) bool { return other == name })
	}
	return a.saveSettings()
}

// joins connects whoever answered one of my open invitations on this remote. Every answer to an invitation of
// mine goes once it was read, also a bad or late one. A box for someone else's invitation stays.
func (a *app) joins(r repo, boxes map[string]string) error {
	key := r.project().key()
	problems := []error{a.tellOver(r, boxes), a.hearOver(r, boxes)}
	for name, tip := range boxes {
		id, ok := strings.CutPrefix(name, "join-")
		if !ok {
			continue
		}
		inv, err := a.invitation(id)
		if err != nil || !inPlace(inv.Place, key) {
			continue
		}
		if err := a.answered(r, name, tip, inv); err != nil {
			problems = append(problems, err)
			continue
		}
		problems = append(problems, r.drop(name, tip))
	}
	return errors.Join(problems...)
}

// answered checks one answer and connects its sender. It fails only when it could not read or save, so that
// the answer stays for the next look.
func (a *app) answered(r repo, name, tip string, inv Invite) error {
	if !inv.open(time.Now()) {
		return nil
	}
	if err := r.fetchBoxes(map[string]string{name: tip}); err != nil {
		return err
	}
	var raw []byte
	if err := r.blobs([]string{tip + ":answer"}, smallBox, func(_ string, data []byte) { raw = data }); err != nil {
		return err
	}
	if len(raw) < publicSize {
		return nil
	}
	public := raw[:publicSize]
	from := keyOf(public)
	var got Answer
	if from == a.key || !a.openFrom(raw[publicSize:], Peer{public, [][]byte{inv.Secret}}, &got, Header{Kind: "join", ID: inv.ID, From: from, To: a.key}) ||
		!personName.MatchString(got.Name) || !isSecret(got.Secret) {
		return nil
	}
	// An invitation for an account takes only a key of that account. Behind a link, GitHub only says who came.
	who := Account{}
	if login := cmp.Or(inv.GitHub, got.GitHub); login != "" {
		var err error
		if who, err = a.confirm(login, from, true); inv.GitHub != "" && errors.Is(err, errNotFound) {
			return nil
		} else if err != nil && !errors.Is(err, errNotFound) {
			return err
		}
	}
	// The person may have cancelled it, or changed someone, since the look began.
	now, err := load(true)
	if err != nil {
		return err
	}
	done, err := now.change()
	if err != nil {
		return err
	}
	defer done()
	if inv, err = now.invitation(inv.ID); err != nil || inv.State != "open" {
		return err
	}
	if now.over(from, who) {
		return nil
	}
	if since(now.removed, Person{Key: from, GitHub: who, Met: inv.Made}) {
		return nil
	}
	if err := now.meet(from, public, got.Secret); err != nil {
		return err
	}
	joined, err := now.welcome(got.Name, from, inv.Place, who, inv.Made)
	if err != nil {
		return err
	}
	inv.State, inv.Joined, inv.Key, inv.Used, inv.Confirmed = "used", joined, from, time.Now(), who.Login
	return now.write(record(invitesDir, inv.ID), inv)
}

// lookForJoins checks the remotes of my projects, and of the checkout in dir, for answers.
func (a *app) lookForJoins(dir string) error {
	paths := slices.Clone(a.settings.Projects)
	if r, err := a.checkout(dir); err == nil && !slices.Contains(paths, r.top) {
		paths = append(paths, r.top)
	}
	var problems []error
	for _, path := range paths {
		r, err := a.checkout(path)
		if err == nil {
			var boxes map[string]string
			if boxes, err = r.boxes(remoteLimit); err == nil {
				err = a.joins(r, boxes)
				asks, bad := a.asks(r, boxes)
				err = errors.Join(err, bad)
				for _, ask := range asks {
					fmt.Printf("%s, %s on GitHub, invites you to %s. To accept: herdctrl join %s\n", ask.Name, ask.GitHub, ask.Place, ask.Link)
				}
			}
		}
		if err != nil {
			problems = append(problems, sorryf("%s: %w", filepath.Base(path), err))
		}
	}
	return errors.Join(problems...)
}

// printInvites is herdctrl invites: it connects whoever answered, and lists what is open.
func (a *app) printInvites() error {
	err := a.lookForJoins(".")
	list := a.shownInvites(time.Now())
	if len(list) == 0 {
		fmt.Println("No invitations. Make one: herdctrl invite [place] --name <their name>")
	}
	for _, inv := range list {
		who := cmp.Or(inv.Label, "someone")
		switch inv.State {
		case "open":
			fmt.Printf("%s, invited %s to %s, not opened yet. Ends %s.\n", who, when(inv.Made), inv.Place, when(inv.Expires))
		case "expired":
			fmt.Printf("%s, invited %s to %s, ended without an answer.\n", who, when(inv.Made), inv.Place)
		case "used":
			if inv.Confirmed != "" {
				fmt.Printf("%s joined you in %s on %s. GitHub confirms that it is %s.\n", inv.Joined, inv.Place, when(inv.Used), inv.Confirmed)
				continue
			}
			fmt.Printf("%s joined you in %s on %s, with the code %s. Check that it is the code they see.\n", inv.Joined, inv.Place, when(inv.Used), inv.Code)
		}
	}
	return err
}
