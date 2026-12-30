package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func (p *person) gists() []string {
	for _, e := range p.env {
		if hub, ok := strings.CutPrefix(e, "GH_HUB="); ok {
			found, _ := filepath.Glob(filepath.Join(hub, "*.gist"))
			return slices.DeleteFunc(found, func(f string) bool {
				data, _ := os.ReadFile(f)
				return !strings.Contains(string(data), `"Login":"`+p.name+`"`)
			})
		}
	}
	return nil
}

func TestUninstallTakesBackWhatHerdctrlLeft(t *testing.T) {
	t.Parallel()
	ana, _, bob := team(t)
	p := ana.p
	ana.do(order{Do: "skill", On: true})
	ana.do(order{Do: "ask", Label: "eve", Place: acme})
	ana.do(order{Do: "invite", Place: acme, Label: "x"})
	if len(p.gists()) != 1 || len(p.branches("ask-")) != 1 || len(p.branches("key-")) != 1 {
		t.Fatalf("nothing to take back: %v %v", p.gists(), p.branches(""))
	}
	home, skill := filepath.Join(p.dir, "herdctrl"), filepath.Join(p.dir, "claude", "skills", "herdctrl")
	if !exists(skill) {
		t.Fatal("no skill")
	}
	if err := errors.Join(writeFile(filepath.Join(home, "run", "take-1.command"), nil), writeFile(filepath.Join(home, "rests.json"), []byte("{}")), writeFile(filepath.Join(home, "update", "x"), nil)); err != nil {
		t.Fatal(err)
	}
	ana.stop()
	says(t, p.herdctrl("uninstall", "--yes"), "is gone")
	if exists(home) || exists(skill) || len(p.gists()) != 0 || len(p.branches("")) != 0 {
		t.Errorf("left: home %v, skill %v, GitHub %v, remote %v", exists(home), exists(skill), p.gists(), p.branches(""))
	}
	if len(bob.p.gists()) != 1 {
		t.Error("bob's key went too")
	}
	says(t, p.herdctrl("uninstall", "--yes"), "is gone") // again, as after a crash
}

func TestUninstallWaitsUntilTheAppHasQuit(t *testing.T) {
	t.Parallel()
	ana := people(t, "ana", "jan")[0]
	ana.app()
	if out, err := ana.try("uninstall", "--yes"); err == nil || !strings.Contains(out, "Quit it first") {
		t.Errorf("removed under a running app: %s", out)
	}
	if !exists(filepath.Join(ana.dir, "herdctrl", "key")) {
		t.Error("the key is gone")
	}
}

func TestUninstallSaysNoToWhatWaits(t *testing.T) {
	both(t, func(t *testing.T) {
		ps := people(t, "ana", "jan")
		ana, jan := ps[0], ps[1]
		for _, p := range ps {
			a := p.app()
			a.adds()
			a.stop()
		}
		ana.herdctrl("pass", "jan", "--yes")
		says(t, ana.herdctrl("uninstall", "--check"), "1 task that you passed on")
		jan.herdctrl("uninstall", "--yes", "--keep")
		if !exists(filepath.Join(jan.dir, "herdctrl", "key")) {
			t.Error("the key was not kept")
		}
		ana.app().task("declined")
	})
}

func TestUninstallRemovesMyOpenTasks(t *testing.T) {
	both(t, func(t *testing.T) {
		ana := people(t, "ana", "jan")[0]
		ana.herdctrl("pass", "jan", "--yes")
		if len(ana.tasks()) != 1 {
			t.Fatal("nothing was sent")
		}
		mine := filepath.Join(ana.dir, "herdctrl", "mine.txt")
		if err := os.WriteFile(mine, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		says(t, ana.herdctrl("uninstall", "--yes"), "not herdctrl's")
		if left := ana.tasks(); len(left) != 0 || !exists(mine) {
			t.Errorf("left on the remote: %v, my file is there: %v", left, exists(mine))
		}
	})
}

func TestUninstallSaysWhatItCannotReach(t *testing.T) {
	t.Parallel()
	ana, _, _ := team(t)
	ana.stop()
	p := ana.p
	gh := filepath.Join(p.dir, "bin")
	if err := errors.Join(os.Mkdir(gh, 0o755), os.WriteFile(filepath.Join(gh, "gh"), []byte("#!/bin/sh\necho offline >&2\nexit 1\n"), 0o755)); err != nil {
		t.Fatal(err)
	}
	for i, e := range p.env {
		if path, ok := strings.CutPrefix(e, "PATH="); ok {
			p.env[i] = "PATH=" + gh + ":" + path
		}
	}
	p.git("remote", "set-url", "origin", filepath.Join(p.dir, "gone.git"))
	says(t, p.herdctrl("uninstall", "--yes"), "This is left", "https://gist.github.com/", "may still be on the remote of "+p.checkout)
}

// The page sends what it shows under the switch, so nothing waits for a search through all folders.
func TestFollowingAddsWhatThePageShows(t *testing.T) {
	t.Parallel()
	ana := people(t, "ana", "jan")[0]
	a := ana.app()
	if v := a.do(order{Do: "follow", Place: acme, On: true, Paths: []string{ana.checkout, "/nowhere"}}); len(v.Projects) != 1 || v.Projects[0].Path != ana.checkout {
		t.Errorf("added %+v", v.Projects)
	}
	if v := a.do(order{Do: "follow", Place: acme}); len(v.Projects) != 0 {
		t.Errorf("left %+v", v.Projects)
	}
	if v := a.do(order{Do: "follow", Place: "github.com/other", On: true, Paths: []string{ana.checkout}}); len(v.Projects) != 0 {
		t.Errorf("another owner's switch added %+v", v.Projects)
	}
}

func TestUninstallLeavesATaskThatIsOpenInAWindow(t *testing.T) {
	t.Parallel()
	ps := people(t, "ana", "jan")
	ana, jan := ps[0], ps[1]
	ana.herdctrl("pass", "jan", "--yes")
	said := filepath.Join(jan.dir, "said")
	jan.agentDoes("echo half > half.txt; HERDCTRL_AS_COMMAND=1 HERDCTRL_HOME='" + filepath.Join(jan.dir, "herdctrl") + "' '" + os.Args[0] + "' uninstall --yes > '" + said + "' 2>&1; echo done > .herdctrl/return.md")
	says(t, jan.herdctrl("take", "--yes"), "Sent.")
	says(t, readFile(t, said), "still open in a window")
	ana.brings()
	if ana.read("half.txt") != "half\n" {
		t.Error("the work was lost")
	}
}
