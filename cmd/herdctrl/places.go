package main

import (
	"cmp"
	"errors"
	"fmt"
	"net"
	"regexp"
	"slices"
	"strings"
)

// A project is known by its origin remote, such as github.com/acme/web. A place is an owner, such as
// github.com/acme, which covers every project of that owner, or one project. Tasks go to and come from a
// person only in projects inside one of their places.

var (
	hostName = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$`)
	pathPart = regexp.MustCompile(`^[a-z0-9._~-]+$`)
)

// split reads a git remote URL (ssh://, https://, git:// or user@host:path) or, when bare is set, also a
// place written as host/owner. Credentials, the port and .git go, and everything is lowercase, because the
// big hosts treat names that way.
func split(text string, bare bool) (host string, path []string, ok bool) {
	text = strings.ToLower(strings.TrimSpace(text))
	var rest string
	if scheme, after, found := strings.Cut(text, "://"); found {
		if !slices.Contains([]string{"ssh", "git+ssh", "ssh+git", "https", "http", "git"}, scheme) {
			return "", nil, false
		}
		host, rest, _ = strings.Cut(after, "/")
		host = host[strings.LastIndex(host, "@")+1:]
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
	} else if before, after, found := strings.Cut(text, ":"); found && !strings.Contains(before, "/") {
		host, rest = before[strings.LastIndex(before, "@")+1:], after
	} else if bare {
		host, rest, _ = strings.Cut(text, "/")
	} else {
		return "", nil, false
	}
	rest = strings.Trim(strings.TrimSuffix(strings.Trim(rest, "/"), ".git"), "/")
	if len(host) < 2 || !hostName.MatchString(host) || rest == "" {
		return "", nil, false
	}
	path = strings.Split(rest, "/")
	for _, part := range path {
		if !pathPart.MatchString(part) || part == "." || part == ".." {
			return "", nil, false
		}
	}
	return host, path, true
}

// identify fills in where a project lives from its remote URL. A remote that is not on a git host leaves it
// empty, and then the project is just mine.
func (p *Project) identify(url string) {
	host, path, ok := split(url, false)
	if !ok || len(path) < 2 {
		p.Host, p.Owner, p.Repo = "", "", ""
		return
	}
	p.Host, p.Owner, p.Repo = host, strings.Join(path[:len(path)-1], "/"), path[len(path)-1]
}

func (p Project) key() string {
	if p.Host == "" {
		return ""
	}
	return p.Host + "/" + p.Owner + "/" + p.Repo
}

// parsePlace accepts github.com/acme, github.com/jan/weekend, or a remote URL.
func parsePlace(text string) (string, error) {
	host, path, ok := split(text, true)
	if !ok {
		return "", sorryf("%q is not a place. Write an owner such as github.com/acme, or a project such as github.com/jan/weekend", text)
	}
	return host + "/" + strings.Join(path, "/"), nil
}

func inPlace(place, key string) bool {
	return key != "" && (key == place || strings.HasPrefix(key, place+"/"))
}

// worksWith says whether this person works with me in the project with this key, by themselves or in a group.
func (a *app) worksWith(p Person, key string) bool {
	return a.covers(p.Places, key) || slices.ContainsFunc(a.settings.Groups, func(g Group) bool {
		return slices.Contains(g.People, p.Name) && a.covers(g.Places, key)
	})
}

// covers leaves out the owner's place for a project that has its own people.
func (a *app) covers(places []string, key string) bool {
	own := slices.Contains(a.settings.Own, key)
	return slices.ContainsFunc(places, func(place string) bool { return inPlace(place, key) && (!own || place == key) })
}

// setOwn gives a project its own people, who are at first those it has now, or gives it those of its owner again.
func (a *app) setOwn(key string, on bool) error {
	if project, err := parsePlace(key); err != nil || project != key || strings.Count(key, "/") < 2 {
		return sorryf("%q is not a project", key)
	}
	if on == slices.Contains(a.settings.Own, key) {
		return nil
	}
	set := func(places *[]string) {
		had := a.covers(*places, key)
		*places = slices.DeleteFunc(*places, func(x string) bool { return x == key })
		if on && had {
			*places = append(*places, key)
		}
	}
	for i := range a.people {
		set(&a.people[i].Places)
	}
	for i := range a.settings.Groups {
		set(&a.settings.Groups[i].Places)
	}
	if on {
		a.settings.Own = append(a.settings.Own, key)
	} else {
		a.settings.Own = slices.DeleteFunc(a.settings.Own, func(x string) bool { return x == key })
	}
	// The settings decide what the places mean. Whichever write is lost, nobody gets a project they did not have.
	if on {
		return errors.Join(a.savePeople(), a.saveSettings())
	}
	return errors.Join(a.saveSettings(), a.savePeople())
}

// project is where a checkout lives, from its remote's URL as configured, before any insteadOf rewrite.
func (r repo) project() Project {
	var p Project
	p.identify(r.url)
	return p
}

// mayShare explains why a task of this project cannot go to this person, or returns nil.
func (a *app) mayShare(p Person, project Project) error {
	key := project.key()
	switch {
	case key == "":
		return sorry("this project's origin is not on a git host such as github.com, so its tasks stay with you")
	case a.worksWith(p, key):
		return nil
	case len(p.Places) == 0:
		return sorryf("you have not chosen where you work with %s yet. To work together in this project, run: herdctrl share %s %s", p.Name, p.Name, key)
	}
	return sorryf("you work with %s only in %s, and %s is outside. To add it, run: herdctrl share %s %s. For one task only, add --once",
		p.Name, strings.Join(p.Places, ", "), key, p.Name, key)
}

func (a *app) share(name, text string, on bool) (string, error) {
	done, err := a.change()
	if err != nil {
		return "", err
	}
	defer done()
	p, err := a.person(name)
	if err != nil {
		return "", err
	}
	if text == "" {
		r, err := a.checkout(".")
		if err != nil {
			return "", err
		}
		if text = r.project().key(); text == "" {
			return "", sorry("this project's origin is not on a git host such as github.com. Give a place: herdctrl share <name> github.com/<owner>")
		}
	}
	place, err := parsePlace(text)
	if err != nil {
		return "", err
	}
	_, short, _ := strings.Cut(place, "/")
	still := func() string {
		if !a.worksWith(*p, place) {
			return ""
		}
		return fmt.Sprintf("You still work with %s in %s, through a wider place or a group. Choose who can help in this one under Projects in the app.", name, short)
	}
	switch {
	case on && a.covers(p.Places, place):
		return fmt.Sprintf("You already work with %s in %s.", name, short), nil
	case !on && !slices.Contains(p.Places, place):
		return cmp.Or(still(), fmt.Sprintf("You did not work with %s in %s. Nothing changed.", name, short)), nil
	case on:
		p.Places = append(slices.DeleteFunc(p.Places, func(x string) bool {
			return inPlace(place, x) && !slices.Contains(a.settings.Own, x)
		}), place)
	default:
		p.Places = slices.DeleteFunc(p.Places, func(x string) bool { return x == place })
	}
	if err := a.savePeople(); err != nil {
		return "", err
	}
	if !on {
		return cmp.Or(still(), fmt.Sprintf("You no longer work with %s in %s.", name, short)), nil
	}
	return fmt.Sprintf("You now work with %s in %s.", name, short), nil
}
