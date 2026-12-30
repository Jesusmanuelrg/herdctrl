package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Inviting someone by their GitHub name needs no link sent to them. The invitation goes in the box
// ask-<id> of a project we can both push to. Their herdctrl shows it when they are signed in with that
// name, and only when GitHub confirms that the key in it is mine. Mine takes the answer only with a key of theirs.

// asking is the file in the box, beside my public key. For is a hash of the person's GitHub name.
type asking struct{ Link, For string }

// Ask is an invitation that waits for me in one of my projects. By is the fingerprint of the person's key, and
// GitHub their name there, confirmed.
type Ask struct{ ID, Name, GitHub, By, Place, Link string }

// Team is who else can push to my projects of one owner. An owner with nobody else has no People.
type Team struct {
	Owner    string // such as github.com/acme
	Projects []string
	People   []Teammate
	Unknown  bool // GitHub did not say who can push to one of them
	NoGh     bool // and never does, because its gh is not signed in here
}

type Teammate struct {
	Name, Login string
	Projects    []Shared
}

// Shared is a project of mine that a teammate can push to. State is "", "asked" or "together".
type Shared struct{ Key, Repo, State string }

const (
	smallBox = 16 << 10 // more than an invitation or an answer to one
	mostAsks = 20       // per project, so that a flood of boxes costs little
)

// askName is the box of an invitation: ask to a GitHub account, key by link.
var askName = regexp.MustCompile(`^(ask|key)-([0-9a-f]{16})$`)

func hashed(login string) string { return digest([]byte("github " + strings.ToLower(login))) }

// shared says how things stand between this account and me in the project with this key.
func (a *app) shared(login, key string, invites []Invite) string {
	if slices.ContainsFunc(a.people, func(p Person) bool { return strings.EqualFold(p.GitHub.Login, login) && a.worksWith(p, key) }) {
		return "together"
	}
	if slices.ContainsFunc(invites, func(i Invite) bool {
		return strings.EqualFold(i.GitHub, login) && i.Place == key && i.open(time.Now())
	}) {
		return "asked"
	}
	return ""
}

func (a *app) teams() ([]Team, error) {
	invites, err := a.invites()
	if err != nil {
		return nil, err
	}
	var out []Team
	var projects []Project
	for _, path := range a.settings.Projects {
		if r, err := a.checkout(path); err == nil {
			if p := r.project(); p.key() != "" && !slices.ContainsFunc(projects, func(x Project) bool { return x.key() == p.key() }) {
				projects = append(projects, p)
			}
		}
	}
	people, unknown := make([][]Teammate, len(projects)), make([]error, len(projects))
	each(projects, func(i int, p Project) {
		if p.Host == onGitHub && a.github.Login != "" {
			people[i], unknown[i] = crewOf(p, a.github.Login)
		}
	})
	for n, p := range projects {
		owner := p.owner()
		i := slices.IndexFunc(out, func(t Team) bool { return t.Owner == owner })
		if i < 0 {
			out = append(out, Team{Owner: owner})
			i = len(out) - 1
		}
		t := &out[i]
		t.Projects, t.Unknown, t.NoGh = append(t.Projects, p.Repo), t.Unknown || unknown[n] != nil, t.NoGh || errors.Is(unknown[n], errNoGh)
		for _, person := range people[n] {
			j := slices.IndexFunc(t.People, func(x Teammate) bool { return x.Login == person.Login })
			if j < 0 {
				t.People = append(t.People, Teammate{Name: person.Name, Login: person.Login})
				j = len(t.People) - 1
			}
			if t.People[j].Name == person.Login {
				t.People[j].Name = person.Name
			}
			t.People[j].Projects = append(t.People[j].Projects, Shared{p.key(), p.Repo, a.shared(person.Login, p.key(), invites)})
		}
	}
	return out, nil
}

// askTeammate invites an account to my projects of one owner that it can push to, or of all owners, and to nothing else.
func (a *app) askTeammate(login, owner string) error {
	login = strings.TrimPrefix(strings.TrimSpace(login), "@")
	if a.github.Login == "" {
		return sorry("sign in with GitHub first")
	}
	if strings.EqualFold(login, a.github.Login) {
		return sorry("that is you")
	}
	var who struct{ Login, Name string }
	err := errNotFound
	if gitHubName.MatchString(login) {
		err = gitHub("GET", "users/"+login, nil, &who)
	}
	if errors.Is(err, errNotFound) {
		return sorry("GitHub has nobody with the name " + shortened(login))
	} else if err != nil {
		return err
	}
	if l, err := a.line(); err != nil {
		return err
	} else if a.github.Gist == "" && l == nil {
		return sorry("their herdctrl cannot check that it is you yet. Send " + who.Login + " an invitation link instead")
	}
	invites, err := a.invites()
	if err != nil {
		return err
	}
	type target struct {
		r   repo
		p   Project
		ok  bool
		err error
	}
	var targets []target
	already := false
	for _, path := range slices.Clone(a.settings.Projects) {
		r, err := a.checkout(path)
		if err != nil {
			continue
		}
		p := r.project()
		if p.Host != onGitHub || owner != "" && !inPlace(owner, p.key()) || slices.ContainsFunc(targets, func(t target) bool { return t.p.key() == p.key() }) {
			continue
		}
		if a.shared(who.Login, p.key(), invites) != "" {
			already = true
			continue
		}
		targets = append(targets, target{r: r, p: p})
	}
	each(targets, func(i int, t target) { targets[i].ok, targets[i].err = canPush(t.p, who.Login) })
	asked := false
	var problems []error
	for _, t := range targets {
		problems = append(problems, t.err)
		if !t.ok {
			continue
		}
		if _, _, err := a.invite("", t.p.key(), cmp.Or(who.Name, who.Login), who.Login); err != nil {
			return err
		}
		forgetCrew(t.p, who.Login)
		asked = true
	}
	switch {
	case asked:
		return nil
	case errors.Is(errors.Join(problems...), errNoGh):
		return sorryf("%w. Without it herdctrl can't see who may push to your projects. Run gh auth login in a terminal, or make a link for them", errNoGh)
	case errors.Join(problems...) != nil:
		return errors.Join(problems...)
	case already:
		return sorry("you already invited " + who.Login + " there, or work together")
	}
	return noAccess{who.Login}
}

// noAccess is a no that the page has more to say about: where to give someone access.
type noAccess struct{ login string }

func (n noAccess) Error() string {
	return n.login + " cannot push to any of your projects there yet. Give them access on GitHub first"
}

// asks reads the invitations on this remote that are for me, and removes those of mine that are over.
func (a *app) asks(r repo, boxes map[string]string) ([]Ask, error) {
	key := r.project().key()
	var problems []error
	wanted := map[string]string{}
	for name, tip := range boxes {
		m := askName.FindStringSubmatch(name)
		if m == nil {
			continue
		}
		if inv, err := a.invitation(m[2]); err == nil {
			if !inv.open(time.Now()) {
				problems = append(problems, r.drop(name, tip))
			}
			continue
		}
		if _, err := os.Stat(filepath.Join(a.home, record(ignoredDir, m[2]))); err != nil && m[1] == "ask" && len(wanted) < mostAsks {
			wanted[name] = tip
		}
	}
	if len(wanted) == 0 || a.github.Login == "" {
		return nil, errors.Join(problems...)
	}
	if err := r.fetchBoxes(wanted); err != nil {
		return nil, errors.Join(append(problems, err)...)
	}
	var specs []string
	for _, tip := range wanted {
		specs = append(specs, tip+":ask")
	}
	files := map[string][]byte{}
	problems = append(problems, r.blobs(specs, smallBox, func(spec string, data []byte) { files[spec] = data }))
	var out []Ask
	for name, tip := range wanted {
		var what asking
		if json.Unmarshal(files[tip+":ask"], &what) != nil || what.For != hashed(a.github.Login) {
			continue
		}
		l, err := parseLink(what.Link)
		if err != nil || l.GitHub == "" || l.Place != key || l.Project != key || "ask-"+l.ID != name || l.Key == a.key || time.Now().After(time.Unix(l.Expires, 0)) ||
			slices.ContainsFunc(a.people, func(p Person) bool { return p.Key == l.Key && a.worksWith(p, key) }) {
			continue
		}
		who, err := a.confirm(l.GitHub, l.Key, false)
		if err != nil {
			if !errors.Is(err, errNotFound) {
				problems = append(problems, err)
			}
			continue // Someone else wrote it, in this person's name.
		}
		if a.over(l.Key, who) {
			continue
		}
		out = append(out, Ask{l.ID, l.Name, who.Login, fingerprint(l.Key), key, what.Link})
	}
	slices.SortFunc(out, func(x, y Ask) int { return cmp.Compare(x.ID, y.ID) })
	return out, errors.Join(problems...)
}

func (a *app) ignoreAsk(id string) error {
	if !taskName.MatchString(id) {
		return sorry("that is not an invitation")
	}
	return a.write(record(ignoredDir, id), time.Now())
}
