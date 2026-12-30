package main

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

// These are the orders of events that .claude/skills/verify-handoff found. Its model holds the rest of them.

func (p *person) onRemote(id string) string {
	if p.wire != nil {
		return strings.Join(p.wire.has(id), " ")
	}
	tip, _, _ := strings.Cut(p.git("ls-remote", "origin", "refs/herdctrl/"+id), "\t")
	return tip
}

// tasks are the names of all boxes, wherever they are, and of the invitations.
func (p *person) tasks() []string {
	names := p.branches("")
	if p.wire != nil {
		p.wire.set(func() { names = slices.AppendSeq(names, maps.Keys(p.wire.boxes)) })
	}
	return names
}

// keeps remembers a box as it is now, and gives a way to put it back later.
func (p *person) keeps(id string) (putBack func()) {
	p.t.Helper()
	if w := p.wire; w != nil {
		var old wireBox
		w.set(func() { old = *w.boxes[id] })
		return func() {
			w.set(func() {
				w.last++
				old.version = w.last
				w.boxes[id] = &old
			})
		}
	}
	tip := p.onRemote(id)
	return func() { p.git("push", "-qf", "origin", tip+":"+boxRefs+id) }
}

func waitFor(t *testing.T, path string) {
	t.Helper()
	eventually(t, "there: "+path, func() bool { return exists(path) })
}

func TestANewerResultIsNotThrownAwayWithAKeptOne(t *testing.T) {
	both(t, func(t *testing.T) {
		ps := people(t, "ana", "jan")
		ana, jan := ps[0], ps[1]
		id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
		jan.agentDoes(finishes)
		jan.herdctrl("take", "--yes")
		ana.write("app.txt", "edited meanwhile\n")
		says(t, ana.brings(), "herdctrl-result/"+id)
		jan.agentDoes("echo later > later.txt")
		says(t, jan.herdctrl("take", id, "--yes"), "Sent.")

		a := ana.app()
		a.do(order{Do: "add project", Path: ana.checkout})
		a.task("back")
		_, problem := a.ask(order{Do: "close", ID: id})
		says(t, problem, "newer result")
		if ana.onRemote(id) == "" {
			t.Error("the newer result is gone from the remote")
		}
	})
}

// A newer result can arrive just when the one before it went into the files.
func TestANewerResultIsFoundAfterOneWasApplied(t *testing.T) {
	both(t, func(t *testing.T) {
		ps := people(t, "ana", "jan")
		ana, jan := ps[0], ps[1]
		id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
		jan.agentDoes(finishes)
		jan.herdctrl("take", "--yes")
		first := jan.keeps(id)
		jan.agentDoes("echo later > later.txt")
		jan.herdctrl("take", id, "--yes")
		newer := jan.keeps(id)
		first()
		says(t, ana.brings(), "Applied to your files")
		says(t, ana.brings(id), "already applied")
		newer()
		says(t, ana.brings(id), "later.txt", "herdctrl-result/"+id)
	})
}

func TestASentResultCannotBeDeclinedAway(t *testing.T) {
	both(t, func(t *testing.T) {
		ps := people(t, "ana", "jan")
		ana, jan := ps[0], ps[1]
		id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
		jan.agentDoes(finishes)
		jan.herdctrl("take", "--yes")
		_, problem := jan.app().ask(order{Do: "decline", ID: id, Project: jan.checkout})
		says(t, problem, "already on its way back")
		says(t, ana.brings(id), "Applied to your files")
	})
}

// Teams block commits and pushes with hooks, signing and rules for line endings. A handover is no commit of theirs, so none
// of it counts.
func TestATeamsGitRulesDoNotStopAHandover(t *testing.T) {
	t.Parallel()
	ps := people(t, "ana", "jan")
	ana, jan := ps[0], ps[1]
	hooks, ran := filepath.Join(ana.dir, "hooks"), filepath.Join(ana.dir, "ran")
	if err := os.Mkdir(hooks, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"pre-commit", "commit-msg", "pre-push", "post-checkout", "post-index-change", "reference-transaction", "pre-applypatch"} {
		if err := os.WriteFile(filepath.Join(hooks, name), []byte("#!/bin/sh\necho "+name+" >> '"+ran+"'\nexit 1\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range ps {
		p.git("config", "commit.gpgSign", "true")
		p.git("config", "push.gpgSign", "true")
		p.git("config", "gpg.program", "false")
		p.git("config", "core.hooksPath", hooks)
		p.git("config", "core.autocrlf", "input")
		p.git("config", "core.safecrlf", "true")
	}
	ana.write("windows.txt", "one\r\ntwo\r\n")
	sent(t, ana.herdctrl("pass", "jan", "--yes"))
	jan.agentDoes(finishes)
	says(t, jan.herdctrl("take", "--yes"), "Sent.")
	says(t, ana.brings(), "Applied to your files")
	if names, err := os.ReadFile(ran); err == nil {
		t.Errorf("these hooks ran: %s", names)
	}
}

func TestOneWindowPerTask(t *testing.T) {
	both(t, func(t *testing.T) {
		ps := people(t, "ana", "jan")
		ana, jan := ps[0], ps[1]
		both := func(p *person, args ...string) {
			t.Helper()
			started, stop := filepath.Join(p.dir, "started"), filepath.Join(p.dir, "stop")
			p.agentDoes(`touch "` + started + `"; n=0; until [ -e "` + stop + `" ] || [ $n -gt 2000 ]; do sleep 0.05; n=$((n+1)); done; ` + finishes)
			var first sync.WaitGroup
			first.Go(func() { _, _ = p.try(args...) })
			waitFor(t, started)
			out, err := p.try(args...)
			if err == nil {
				t.Errorf("two windows ran %v", args)
			}
			says(t, out, "another window")
			if err := os.WriteFile(stop, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			first.Wait()
		}
		id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
		both(jan, "take", id, "--yes")
		ana.brings()
		both(ana, "continue", id)
	})
}

func TestATaskTakenDuringALookStays(t *testing.T) {
	ps := people(t, "ana", "jan")
	ana, jan := ps[0], ps[1]
	id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
	seen := ana.onRemote(id)
	jan.agentDoes("true")
	jan.herdctrl("take", id, "--yes")

	t.Setenv("HERDCTRL_HOME", filepath.Join(ana.dir, "herdctrl"))
	a, err := load(true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.withdraw(id, seen); err == nil || ana.onRemote(id) == "" {
		t.Error("the task was taken away from someone who had just taken it")
	}
	if _, err := a.withdraw(id, ""); err != nil || ana.onRemote(id) != "" {
		t.Errorf("the sender cannot take it back: %v", err)
	}
}

func TestATaskIsKnownWhenHerdctrlEndsWhileSending(t *testing.T) {
	t.Parallel()
	ana := people(t, "ana", "jan")[0]
	arrived := filepath.Join(ana.dir, "arrived")
	hook := filepath.Join(ana.dir, "..", "remote.git", "hooks", "post-receive")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\ntouch '"+arrived+"'\nsleep 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "pass", "jan", "--yes")
	cmd.Dir, cmd.Env = ana.checkout, append(append(os.Environ(), ana.env...), "HERDCTRL_AS_COMMAND=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, arrived)
	_ = cmd.Process.Kill()
	_ = cmd.Wait()

	a := ana.app()
	a.do(order{Do: "add project", Path: ana.checkout})
	a.task("asked")
}

// Whoever can push can keep the branch of a task and put it back when the task is over.
func TestAnOldTaskPutBackDoesNotRunAgain(t *testing.T) {
	t.Parallel()
	ps := people(t, "ana", "jan")
	ana, jan := ps[0], ps[1]
	id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
	old := ana.onRemote(id)
	jan.agentDoes("true")
	jan.herdctrl("take", id, "--yes")
	ana.herdctrl("withdraw", id)
	jan.git("push", "-q", "origin", old+":refs/herdctrl/"+id)
	out, err := jan.try("take", id, "--yes")
	if err == nil {
		t.Errorf("the old task ran again:\n%s", out)
	}
	j := jan.app()
	j.do(order{Do: "add project", Path: jan.checkout})
	if asks := j.do(order{Do: "look"}).Requests; len(asks) > 0 {
		t.Errorf("the app offers it: %+v", asks)
	}

	ana.herdctrl("withdraw", id)
	if again := sent(t, ana.herdctrl("pass", "jan", "--yes")); again != id {
		t.Fatalf("the same task has another ID: %s and %s", id, again)
	}
	jan.agentDoes(finishes)
	says(t, jan.herdctrl("take", id, "--yes"), "Sent.")
}

func TestATaskTooLargeToReadIsNotSent(t *testing.T) {
	both(t, func(t *testing.T) {
		ana := people(t, "ana", "jan")[0]
		ana.write("large.txt", strings.Repeat("a line of a large file\n", 1_200_000))
		out, err := ana.try("pass", "jan", "--yes", "--include", "large.txt")
		if err == nil {
			t.Error("it was sent, and nobody can open it")
		}
		says(t, out, "too large to send")
		if left := ana.tasks(); len(left) > 0 {
			t.Errorf("sent: %q", left)
		}
	})
}
