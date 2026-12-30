package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// savesOften makes a person's herdctrl save at almost every look at the usage.
func (p *person) savesOften() {
	p.env = append(p.env, "HERDCTRL_METER_EVERY=50ms", "HERDCTRL_SAVE_EVERY=100ms")
}

// saved waits until the box of the task that this person sent holds a save that adds a line with this text.
func (p *person) saved(id, text string) (got *parcel) {
	p.t.Helper()
	eventually(p.t, "saved with "+text, func() bool {
		got = p.box(id)
		return got != nil && got.saved != nil && strings.Contains(string(got.saved.Patch), "+"+text)
	})
	return got
}

func (p *person) box(id string) *parcel {
	p.t.Helper()
	a := p.loaded()
	r, err := a.checkout(p.checkout)
	if err != nil {
		p.t.Fatal(err)
	}
	if p.wire != nil {
		online := a.lookOnLine()
		all, err := a.parcels(r.project().key(), online.in(r.project()), true)
		if err = errors.Join(online.away, err); err != nil {
			p.t.Fatal(err)
		}
		if i := slices.IndexFunc(all, func(q parcel) bool { return q.ID == id }); i >= 0 {
			return &all[i]
		}
		return nil
	}
	p.git("fetch", "-q", "origin", boxRefs+"*:refs/seen/*", "--force", "--prune")
	tip := p.git("for-each-ref", "--format=%(objectname)", "refs/seen/"+id)
	all, err := a.parcels(r.project().key(), []cargo{{by: r, versions: map[string]string{id: tip}}}, true)
	if err != nil {
		p.t.Fatal(err)
	}
	if tip == "" || len(all) != 1 {
		return nil
	}
	return &all[0]
}

// inWindow runs herdctrl as in a terminal, and gives its process and a way to wait for what it said.
func (p *person) inWindow(args ...string) (*exec.Cmd, func() string) {
	p.t.Helper()
	cmd := exec.Command(os.Args[0], args...)
	var out strings.Builder
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = p.checkout, append(append(os.Environ(), p.env...), "HERDCTRL_AS_COMMAND=1"), &out, &out
	cmd.WaitDelay = time.Second // An agent whose herdctrl was killed keeps the output open.
	if err := cmd.Start(); err != nil {
		p.t.Fatal(err)
	}
	wait := sync.OnceValue(func() string { _ = cmd.Wait(); return out.String() })
	p.t.Cleanup(func() { _ = cmd.Process.Kill(); wait() })
	return cmd, wait
}

func (p *person) killAgent() {
	_, _ = p.exec(nil, "kill", "-9", strings.TrimSpace(readFile(p.t, filepath.Join(p.dir, "pid"))))
}

func TestTheSenderGetsTheWorkOfATakerWhoDied(t *testing.T) {
	both(t, func(t *testing.T) {
		ps := people(t, "ana", "jan")
		ana, jan := ps[0], ps[1]
		id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
		jan.savesOften()
		plant := filepath.Join(jan.dir, "plant") // The environment of the agent would lose it.
		if err := os.WriteFile(plant, []byte("key "+plantedKey), 0o600); err != nil {
			t.Fatal(err)
		}
		jan.agentDoes(`echo 'goal understood' > .herdctrl/summary.md; echo A=b > .env; cp '` + plant + `' notes.txt; ` + worksLong)
		take, said := jan.inWindow("take", id, "--yes")
		ana.saved(id, "half")
		_ = take.Process.Kill()
		jan.killAgent()
		says(t, said(), "While it runs, what is done so far goes to ana, sealed")

		before := ana.onRemote(id)
		a := ana.app()
		a.do(order{Do: "add project", Path: ana.checkout})
		if got := a.task("taken"); !got.Saved || got.Progress != "Last saved just now." {
			t.Errorf("the app shows %+v", got)
		}
		says(t, ana.herdctrl("tasks"), "Last saved just now", "herdctrl back "+id)
		says(t, ana.brings(), "Waiting for jan", "Last saved", "herdctrl back "+id, "Nothing to bring back")
		says(t, ana.herdctrl("back", id), "goal understood", "Not finished", "half.txt", ".env: its name", "notes.txt: holds", "Take the task back with this?", "Nothing changed")
		if ana.onRemote(id) != before || ana.read("half.txt") != "missing" {
			t.Error("the task was taken back without a yes")
		}
		out := ana.brings(id)
		says(t, out, "Applied to your files")
		silent(t, out, plantedKey)
		if ana.read("half.txt") != "half\n" || ana.read(".env") != "missing" || ana.read("notes.txt") != "missing" || ana.onRemote(id) != "" {
			t.Errorf("half.txt %q, .env %q, notes.txt %q", ana.read("half.txt"), ana.read(".env"), ana.read("notes.txt"))
		}
		if out, err := jan.try("take", id, "--yes"); err == nil {
			t.Errorf("jan went on:\n%s", out)
		}
	})
}

func TestTakingBackStopsAnAgentInAWindow(t *testing.T) {
	both(t, func(t *testing.T) {
		ps := people(t, "ana", "jan")
		ana, jan := ps[0], ps[1]
		id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
		jan.savesOften()
		jan.agentDoes(finishes + "; " + worksLong) // It changes nothing more, and hears of it all the same.
		_, said := jan.inWindow("take", id, "--yes")
		ana.saved(id, "half")
		once := ana.onRemote(id)
		time.Sleep(time.Second)
		if ana.onRemote(id) != once {
			t.Error("it saved again although nothing changed")
		}
		ana.write("app.txt", "edited meanwhile\n") // So the work goes on a branch, and the box stays.
		says(t, ana.brings(id), "herdctrl-result/"+id)
		over := ana.onRemote(id)
		says(t, said(), "Stopped, because the sender took this task back", jan.copyOf(id))
		jan.ends()
		jan.agentDoes("echo late > late.txt; " + finishes)
		out, err := jan.try("take", id, "--yes")
		if err == nil {
			t.Errorf("jan went on:\n%s", out)
		}
		says(t, out, "ana took this task back with what was done")
		j := jan.app()
		j.do(order{Do: "add project", Path: jan.checkout})
		j.request("")
		if ana.onRemote(id) != over {
			t.Error("jan changed the box after ana took the task back")
		}
		if got := ana.git("show", "herdctrl-result/"+id+":half.txt"); got != "half" {
			t.Errorf("the branch holds %q", got)
		}
	})
}

func TestTakingBackStopsATaskThatStartedByItself(t *testing.T) {
	both(t, func(t *testing.T) {
		ana, jan, a, j := autopilots(t, worksLong, "HERDCTRL_SAVE_EVERY=100ms")
		ana.herdctrl("settings", "when-back=put", "--yes")
		id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
		j.request("running")
		ana.saved(id, "half")
		a.task("taken")
		a.task("taken") // The watcher never takes it over by itself.
		seen := a.do(order{Do: "show", Mine: true, ID: id, Project: ana.checkout})
		says(t, seen.Patch, "+half")
		if _, problem := a.ask(order{Do: "back", ID: id, Project: ana.checkout, Seen: "an older one"}); !strings.Contains(problem, "more was saved") {
			t.Errorf("a save that was not seen was taken: %q", problem)
		}
		says(t, a.do(order{Do: "back", ID: id, Project: ana.checkout, Seen: seen.Seen}).Said, "Applied")
		j.request("")
		jan.ends()
		if ana.read("half.txt") != "half\n" || ana.onRemote(id) != "" {
			t.Errorf("half.txt %q, on the remote %q", ana.read("half.txt"), ana.onRemote(id))
		}
	})
}

func TestAQuestionKeepsTheSave(t *testing.T) {
	both(t, func(t *testing.T) {
		ana, _, a, j := autopilots(t, `if ls .herdctrl/answer-*.md; then `+worksLong+`
else echo first > first.txt; echo "Blue or red?" > .herdctrl/question.md; fi`)
		id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
		j.request("asking") // It ended long before the first save was due, so the question brought this one.
		if got := a.task("asking"); !got.Saved {
			t.Errorf("the question came without what is done: %+v", got)
		}
		ana.saved(id, "first")
		ana.herdctrl("reply", id, "Blue")
		if got := ana.box(id); got.saved == nil || got.reply == nil || got.question == nil {
			t.Error("the reply lost something in the box")
		}
		j.request("running")
		ana.brings(id)
		j.request("")
		if ana.read("first.txt") != "first\n" {
			t.Error("the work from before the question is gone")
		}
	})
}

// The sender may answer while a person has the task open in a window. That changes the box, and is no reason to stop.
func TestAReplyDuringAWindowStopsNothing(t *testing.T) {
	both(t, func(t *testing.T) {
		ana, jan, _, j := autopilots(t, `echo "Blue or red?" > .herdctrl/question.md; echo half > half.txt`, "HERDCTRL_SAVE_EVERY=100ms")
		id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
		j.request("asking")
		stop := filepath.Join(jan.dir, "stop")
		jan.agentDoes(`touch "${AGENT_LOG%/log}/open"; n=0; until ls .herdctrl/answer-*.md && [ -e "` + stop + `" ] || [ $n -gt 2000 ]; do sleep 0.05; n=$((n+1)); done; ls .herdctrl/answer-*.md || exit 1; ` + finishes)
		_, said := jan.inWindow("take", id, "--yes")
		waitFor(t, filepath.Join(jan.dir, "open"))
		ana.herdctrl("reply", id, "Blue")
		if err := os.WriteFile(stop, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		says(t, said(), "Sent.")
		ana.brings()
		if ana.read("half.txt") != "half\n" || ana.read("added.txt") != "new\n" {
			t.Error("the result did not come")
		}
	})
}

func TestARemoteOutOfReachDoesNotStopATask(t *testing.T) {
	t.Parallel()
	ps := people(t, "ana", "jan")
	ana, jan := ps[0], ps[1]
	id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
	jan.savesOften()
	first, second := filepath.Join(jan.dir, "first"), filepath.Join(jan.dir, "second")
	wait := func(path string) string {
		return `n=0; until [ -e "` + path + `" ] || [ $n -gt 2000 ]; do sleep 0.05; n=$((n+1)); done; `
	}
	jan.agentDoes(`echo one > one.txt; ` + wait(first) + `echo two > two.txt; ` + wait(second) + finishes)
	_, said := jan.inWindow("take", id, "--yes")
	ana.saved(id, "one")
	remote := filepath.Join(ana.dir, "..", "remote.git")
	if err := os.Rename(remote, remote+" away"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(first, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second) // Several saves fail.
	if err := os.Rename(remote+" away", remote); err != nil {
		t.Fatal(err)
	}
	ana.saved(id, "two")
	if err := os.WriteFile(second, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	says(t, said(), "Sent.")
	if got := ana.box(id); got.saved != nil || got.back == nil {
		t.Error("the box holds a save beside its result")
	}
	says(t, ana.brings(), "tests pass", "Applied")
}

// A push can arrive while its answer gets lost. The next one must not take that for the sender's change.
func TestASaveWhoseAnswerIsLostHoldsNothingUp(t *testing.T) {
	ps := people(t, "ana", "jan")
	ana, jan := ps[0], ps[1]
	id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
	jan.agentDoes("echo half > half.txt; exit 1")
	jan.herdctrl("take", id, "--yes")
	t.Setenv("HERDCTRL_HOME", filepath.Join(jan.dir, "herdctrl")) // The rest runs in this process.
	a := jan.loaded()
	_, p, err := a.find(jan.checkout, id, false)
	if err != nil {
		t.Fatal(err)
	}
	stale := *p
	if err := a.save(p, jan.copyOf(id)); err != nil || p.saved == nil {
		t.Fatalf("not saved: %v", err)
	}
	if err := a.put(&stale, "save", map[string][]byte{"saved": p.rawSaved}); err != nil {
		t.Errorf("held up by its own save: %v", err)
	}
	ana.herdctrl("withdraw", id)
	if err := a.save(&stale, jan.copyOf(id)); !isOver(err) {
		t.Errorf("a save after the task was taken back: %v", err)
	}
}

func TestATaskThatIsGivenBackKeepsItsSave(t *testing.T) {
	both(t, func(t *testing.T) {
		ana, jan, a, j := autopilots(t, worksLong, "HERDCTRL_SAVE_EVERY=100ms")
		id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
		j.request("running")
		ana.saved(id, "half")
		j.do(order{Do: "decline", Project: jan.checkout, ID: id})
		jan.ends()
		if got := a.task("declined"); !got.Saved {
			t.Errorf("the save is gone: %+v", got)
		}
		says(t, ana.herdctrl("withdraw", id), "without what jan had done")
		if ana.onRemote(id) != "" || ana.read("half.txt") != "missing" {
			t.Error("withdraw did not discard it")
		}
	})
}

// Anyone who can push could move a save to where the result is, so the watcher leaves it to the person.
func TestTheWatcherBringsNoSaveIn(t *testing.T) {
	ana, _, a, j := autopilots(t, worksLong, "HERDCTRL_SAVE_EVERY=100ms")
	ana.herdctrl("settings", "when-back=put", "--yes")
	id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
	j.request("running")
	p := ana.saved(id, "half")
	t.Setenv("HERDCTRL_HOME", filepath.Join(ana.dir, "herdctrl"))
	if err := ana.loaded().takeOver(p); err != nil { // As when herdctrl ends right after it.
		t.Fatal(err)
	}
	if got := a.task("back"); !got.Saved || ana.read("half.txt") != "missing" {
		t.Errorf("it went in by itself: %+v", got)
	}
	j.request("")
	says(t, ana.brings(), "Not finished", "Applied")
}

func TestProgressClaimsNoMoreThanItKnows(t *testing.T) {
	t.Parallel()
	now := time.Now()
	at := func(ago time.Duration) Header { return Header{Sent: now.Add(-ago)} }
	claim := &Claim{Header: at(time.Hour)}
	for want, p := range map[string]parcel{
		"":                           {},
		"Last saved 3 minutes ago.":  {claim: claim, saved: &Result{Header: at(3 * time.Minute)}},
		"Last saved 14 minutes ago.": {claim: claim, saved: &Result{Header: at(14 * time.Minute)}, reply: &Reply{Header: at(time.Minute)}},
		"Last saved 40 minutes ago. Their agent has changed nothing since then, or their computer is asleep, closed or offline.": {claim: claim, saved: &Result{Header: at(40 * time.Minute)}},
		"Last saved just now.": {claim: claim, saved: &Result{Header: at(-time.Hour)}}, // Their clock is ahead.
	} {
		if got := p.progress(now); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	if got := (parcel{claim: claim}).progress(now); !strings.HasPrefix(got, "Nothing is saved yet.") {
		t.Errorf("without a save: %q", got)
	}
}
