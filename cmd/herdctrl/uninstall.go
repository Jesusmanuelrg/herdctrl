package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// leaving says what would be lost if I removed herdctrl now, one sentence each.
func (a *app) leaving() (out []string, err error) {
	handoffs, err := a.handoffs()
	if err != nil {
		return nil, err
	}
	open := 0
	for _, h := range handoffs {
		if h.open() {
			open++
		}
	}
	if open > 0 {
		out = append(out, count(open, "task", "tasks")+" that you passed on and did not finish. What teammates did for you there is lost.")
	}
	copies, _ := os.ReadDir(filepath.Join(a.home, workDir))
	if len(copies) > 0 {
		out = append(out, count(len(copies), "copy", "copies")+" of teammates' tasks in "+filepath.Join(a.home, workDir)+".")
	}
	return out, nil
}

func count(n int, one, more string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprint(n, " ", more)
}

// uninstall takes back all that herdctrl put outside its program: my key on GitHub, my boxes on the projects' remotes,
// the skill of my agents and herdctrl's own folder, unless keep is set. What it cannot reach does not stop the rest, and
// comes back as a list for the person. It can run again.
func (a *app) uninstall(keep bool) (left []string, err error) {
	file, err := lockFile(filepath.Join(a.home, runsFile), 100, 100*time.Millisecond) // The app may be stopping.
	if errors.Is(err, errLocked) {
		return nil, sorry("herdctrl is still running. Quit it first")
	} else if err != nil {
		return nil, err
	}
	defer file.Close()
	if err := a.nothingRuns(); err != nil {
		return nil, err
	}
	if gist := a.github.Gist; gist != "" {
		if gone, err := a.signOut(); err != nil {
			return nil, err
		} else if !gone {
			left = append(left, "Your key is still on GitHub. Delete it at https://gist.github.com/"+gist)
		}
	}
	remotes, err := a.takeBoxes()
	if err != nil {
		return left, err
	}
	left = append(left, remotes...)
	if err := a.unlinkCloud(); err != nil { // Until here, tasks that went through the cloud could still be taken back.
		left = append(left, "Your key may still be on your cloud machine. Its dashboard can unlink this computer")
	}
	for _, name := range planNames() { // The logins in the folders that go with it.
		if g, err := program(name); !first(name) && !keep && err == nil && g.signOut() != nil {
			left = append(left, "Your "+a.shown(name)+" may still be signed in. Its account page can sign this computer out")
		}
	}
	if hasSkill() {
		if _, err := setSkill(false); err != nil {
			left = append(left, "The herdctrl skill is still in your agents' folders. "+capital(inWords(err)))
		}
	}
	if place, err := installedAt(); err == nil {
		cleanUp(a.home, place) // A new version may wait there.
	}
	if keep {
		return left, nil
	}
	file.Close()                    // Windows deletes no open file.
	for _, name := range ownFiles { // HERDCTRL_HOME can be a folder that holds other things too.
		found, _ := filepath.Glob(filepath.Join(a.home, name))
		for _, path := range found {
			if err := os.RemoveAll(path); err != nil {
				left = append(left, "The folder "+a.home+". "+capital(inWords(err)))
			}
		}
	}
	if err := os.Remove(a.home); err != nil && len(left) == 0 {
		left = append(left, "The folder "+a.home+", with files that are not herdctrl's")
	}
	return left, nil
}

// nothingRuns waits for a task that the app started, which ends soon after the app. One in a window of its own is for me to
// end, because its agent works in the folder that would go.
func (a *app) nothingRuns() error {
	open, _ := os.ReadDir(filepath.Join(a.home, runningDir))
	for _, f := range open {
		if !taskName.MatchString(f.Name()) {
			continue
		}
		for tries := 0; ; tries++ {
			done, err := a.only(f.Name())
			if err == nil {
				done()
				break
			}
			if tries == 150 {
				return sorryf("the task %s is still open in a window. Finish it or close that window first", f.Name())
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	return nil
}

// takeBoxes deletes my invitations and tasks from the remotes, and says no to tasks that wait for me, so that nobody
// waits for a computer without herdctrl.
func (a *app) takeBoxes() (left []string, err error) {
	invites, err := a.invites()
	if err != nil {
		return nil, err
	}
	handoffs, err := a.handoffs()
	if err != nil {
		return nil, err
	}
	mine := map[string]bool{}
	for _, inv := range invites {
		if err := a.cancelInvite(inv.ID); err != nil {
			return nil, err
		}
		for _, kind := range []string{"ask-", "key-", "join-"} {
			mine[kind+inv.ID] = true
		}
	}
	projects := slices.Clone(a.settings.Projects)
	for _, h := range handoffs {
		mine[h.ID] = true
		if !slices.Contains(projects, h.Project) && exists(h.Project) {
			projects = append(projects, h.Project)
		}
	}
	online := a.lookOnLine()
	problems := make([]string, len(projects))
	each(projects, func(i int, path string) {
		if !exists(path) {
			return
		}
		got := a.readProject(path, remoteLimit)
		if got.r.top == "" { // It is no longer a checkout with a remote, so nothing of mine can be found from it.
			return
		}
		err := got.err
		if len(online.in(got.r.project())) > 0 {
			err = errors.Join(err, online.away)
		}
		for _, c := range online.carriers(got.r, got.boxes) {
			err = errors.Join(err, a.clear(c, got.r.project(), mine))
		}
		if err != nil {
			problems[i] = "Invitations or tasks may still be on the remote of " + path + ". " + capital(inWords(err))
		}
	})
	for _, h := range handoffs {
		if h.open() {
			h.State = "withdrawn"
			if err := a.saveHandoff(h); err != nil {
				return nil, err
			}
		}
	}
	return slices.DeleteFunc(problems, func(p string) bool { return p == "" }), nil
}

func (a *app) clear(c cargo, project Project, mine map[string]bool) error {
	theirs, err := a.parcels(project.key(), []cargo{c}, false)
	problems := []error{err}
	if has, _ := a.whoIsWho(false); has.several() { // My other computers go on with them.
		theirs = nil
	}
	for _, p := range theirs {
		if p.back == nil && !p.declined() {
			problems = append(problems, a.answer(&p, true, ""))
		}
	}
	for name, tip := range c.versions {
		if mine[name] {
			problems = append(problems, c.by.drop(name, tip))
		}
	}
	return errors.Join(problems...)
}

// printUninstall is the command. With check, it only says what would be lost, which the Mac app shows before it asks.
func (a *app) printUninstall(keep, check bool) error {
	lost, err := a.leaving()
	if err != nil {
		return err
	}
	if check {
		if len(lost) > 0 {
			fmt.Println(strings.Join(lost, "\n"))
		}
		return nil
	}
	fmt.Println("This takes your key off GitHub, your invitations and tasks off your projects' remotes, and the herdctrl skill from your agents.")
	if keep {
		fmt.Println("Your key, people and copies of tasks stay in " + a.home + ".")
	} else {
		fmt.Println("It also deletes " + a.home + " with your key, people and settings. To come back, you connect with everyone again.")
		if len(lost) > 0 {
			fmt.Println("\nThis goes too:\n  " + strings.Join(lost, "\n  "))
		}
	}
	if !a.ask("Go on?", nil) {
		return sorry("nothing was removed")
	}
	fullPath()
	left, err := a.uninstall(keep)
	if err != nil {
		return err
	}
	if len(left) > 0 {
		fmt.Println("\nThis is left:\n  " + strings.Join(left, "\n  "))
		return nil
	}
	fmt.Println("Everything that herdctrl put on GitHub, on your remotes and in your agents is gone.")
	return nil
}
