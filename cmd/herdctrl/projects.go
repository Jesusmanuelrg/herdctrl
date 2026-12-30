package main

import (
	"cmp"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Project is a checkout I added. Host, Owner and Repo come from its origin, and are empty when that is not on
// a git host. Agents are mine that were used there recently, People those I work with there.
type Project struct {
	Path, Name, Host, Owner, Repo string
	Kind                          string // of the owner on GitHub, "Organization" or "User", when I am signed in
	Agents, People                []string
	Problem                       string
	Uses                          []Use  // which of my plans work here, and why the others do not
	Company                       string // that this is a project of
	Friends                       bool   // people outside that company may help too
}

// suggest lists the projects with recent sessions that herdctrl does not watch yet, latest first. A project with
// several checkouts comes once.
func (a *app) suggest() []Project {
	type used struct {
		last   time.Time
		agents []string
	}
	folders := map[string]used{}
	files := sessionFiles("", time.Now().Add(-30*24*time.Hour))
	cwds := make([]string, len(files))
	each(files, func(i int, f sessionFile) { cwds[i], _ = f.cwd() })
	for i, f := range files {
		cwd := cwds[i]
		if cwd == "" {
			continue
		}
		u := folders[cwd]
		if f.changed.After(u.last) {
			u.last = f.changed
		}
		if !slices.Contains(u.agents, f.agent) {
			u.agents = append(u.agents, f.agent)
		}
		folders[cwd] = u
	}
	type found struct {
		Project
		last   time.Time
		linked bool // a worktree, which often goes away again
	}
	var all []found
	var adding sync.Mutex
	each(slices.Collect(maps.Keys(folders)), func(_ int, cwd string) {
		r, err := a.checkout(cwd)
		if err != nil || strings.HasPrefix(r.top, filepath.Join(a.home, workDir)) {
			return
		}
		p := r.project()
		p.Path, p.Name, p.Agents = r.top, cmp.Or(p.Repo, filepath.Base(r.top)), folders[cwd].agents
		git, err := os.Stat(filepath.Join(r.top, ".git"))
		adding.Lock()
		defer adding.Unlock()
		all = append(all, found{p, folders[cwd].last, err == nil && !git.IsDir()})
	})
	slices.SortFunc(all, func(x, y found) int { return cmp.Or(y.last.Compare(x.last), cmp.Compare(x.Path, y.Path)) })
	seen := map[string]bool{}
	for _, path := range a.settings.Projects {
		seen[path] = true
		if r, err := a.checkout(path); err == nil && r.project().key() != "" {
			seen[r.project().key()] = true
		}
	}
	var out []Project
	for _, linked := range []bool{false, true} {
		for _, p := range all {
			if key := cmp.Or(p.key(), p.Path); p.linked == linked && !seen[key] && !seen[p.Path] {
				seen[key], seen[p.Path] = true, true
				out = append(out, p.Project)
			}
		}
	}
	return out
}

// owner is the place that covers a project and the others of its owner.
func (p Project) owner() string {
	if p.Host == "" {
		return ""
	}
	return p.Host + "/" + p.Owner
}

func (s Settings) follows(p Project) bool {
	return p.Host != "" && !slices.Contains(s.Skipped, p.Path) && (slices.Contains(s.Follow, "*") || slices.Contains(s.Follow, p.owner()))
}

// follow makes herdctrl add every project of an owner, or with "*" of every owner, also those I first use later.
// Off, it removes them.
func (a *app) follow(place string, on bool) error {
	if known, err := parsePlace(place); place != "*" && (err != nil || known != place) {
		return sorryf("%q is not a place", place)
	}
	done, err := a.change()
	if err != nil {
		return err
	}
	defer done()
	in := func(path string) bool {
		r, err := a.checkout(path)
		if err != nil {
			return false
		}
		owner := r.project().owner()
		return owner != "" && (place == "*" || owner == place)
	}
	s := &a.settings
	s.Follow = slices.DeleteFunc(s.Follow, func(x string) bool { return x == place || place == "*" })
	if on {
		s.Follow = append(s.Follow, place)
		s.Skipped = slices.DeleteFunc(s.Skipped, in)
		return a.saveSettings()
	}
	if i := slices.Index(s.Follow, "*"); i >= 0 { // Every other owner stays.
		s.Follow = slices.Delete(s.Follow, i, i+1)
		for _, path := range s.Projects {
			if r, err := a.checkout(path); err == nil && !slices.Contains(s.Follow, r.project().owner()) && r.project().owner() != "" {
				s.Follow = append(s.Follow, r.project().owner())
			}
		}
		s.Follow = slices.DeleteFunc(s.Follow, func(x string) bool { return x == place })
	}
	s.Projects = slices.DeleteFunc(s.Projects, in)
	return a.saveSettings()
}

func (a *app) projectsAt(paths []string) []Project {
	found := make([]Project, len(paths))
	each(paths, func(i int, path string) {
		if r, err := a.checkout(path); err == nil {
			found[i] = r.project()
			found[i].Path = r.top
		}
	})
	return found
}

// addFollowed takes what suggest found, for the owners I follow.
func (a *app) addFollowed(found []Project) error {
	done, err := a.change()
	if err != nil {
		return err
	}
	defer done()
	had := len(a.settings.Projects)
	for _, p := range found {
		if a.settings.follows(p) && !slices.Contains(a.settings.Projects, p.Path) {
			a.settings.Projects = append(a.settings.Projects, p.Path)
		}
	}
	if len(a.settings.Projects) == had {
		return nil
	}
	return a.saveSettings()
}

// follow adds the projects that the person saw under the switch. Looking for others takes a while, so without a list
// it does that at once, and with one the watcher does it later.
func (s *server) follow(place string, on bool, paths []string) error {
	a, err := load(true)
	if err == nil {
		err = a.follow(place, on)
	}
	if err == nil && on && len(paths) > 0 {
		err = a.addFollowed(a.projectsAt(paths))
	} else if err == nil && on {
		err = s.addFollowed()
	}
	return err
}

// addFollowed looks for new projects of the owners I follow. Finding them takes a while, so nothing waits for it.
func (s *server) addFollowed() error {
	a, err := load(true)
	if err != nil || len(a.settings.Follow) == 0 {
		return err
	}
	return a.addFollowed(a.suggest())
}

func (a *app) addProject(path string) error {
	if rest, ok := strings.CutPrefix(strings.TrimSpace(path), "~"); ok {
		home, _ := os.UserHomeDir()
		path = home + rest
	}
	if !filepath.IsAbs(strings.TrimSpace(path)) {
		return sorry("give the full path of the project's folder")
	}
	r, err := a.checkout(strings.TrimSpace(path))
	if err != nil {
		return err
	}
	if slices.Contains(a.settings.Projects, r.top) {
		return nil
	}
	a.settings.Projects = append(a.settings.Projects, r.top)
	a.settings.Skipped = slices.DeleteFunc(a.settings.Skipped, func(p string) bool { return p == r.top })
	return a.saveSettings()
}

func (a *app) removeProject(path string) error {
	a.settings.Projects = slices.DeleteFunc(a.settings.Projects, func(p string) bool { return p == path })
	if len(a.settings.Follow) > 0 && !slices.Contains(a.settings.Skipped, path) {
		a.settings.Skipped = append(a.settings.Skipped, path)
	}
	return a.saveSettings()
}
