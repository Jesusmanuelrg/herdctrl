package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// These are the commands that an agent runs when its person tells it to.

func TestPassingWithoutANameFollowsTheRules(t *testing.T) {
	t.Parallel()
	ana := people(t, "ana", "jan")[0]
	ana.herdctrl("rule", "jan", "auto=no")
	out, err := ana.try("pass", "--yes")
	if err == nil {
		t.Error("the task went to someone the rules leave out")
	}
	says(t, out, "leave nobody to ask")
	ana.herdctrl("rule", "jan", "auto=yes")
	out = ana.herdctrl("pass", "--yes")
	id := sent(t, out)
	says(t, out, "jan can now run")
	ana.session("s1", human("Build the login page"), agentSays("One more thing"))
	out, _ = ana.try("pass", "--yes")
	says(t, out, "already passed this on", "withdraw "+id)
	ana.herdctrl("withdraw", id)
	says(t, ana.herdctrl("pass", "--yes"), "jan can now run")
}

func TestOnceSkipsMyRulesAndChangesNone(t *testing.T) {
	t.Parallel()
	ps := people(t, "ana", "jan")
	ana, jan := ps[0], ps[1]
	ana.herdctrl("unshare", "jan", acme)
	if out, err := ana.try("pass", "jan", "--yes"); err == nil {
		t.Errorf("the task went without --once:\n%s", out)
	}
	id := sent(t, ana.herdctrl("pass", "jan", "--once", "--yes"))
	jan.agentDoes(finishes)
	jan.herdctrl("take", id, "--yes")
	says(t, ana.brings(id), "Applied to your files")
	if places := ana.loaded().people[0].Places; len(places) > 0 {
		t.Errorf("jan now helps in %q", places)
	}

	jan.herdctrl("unshare", "ana", acme)
	ana.write("app.txt", "more work\n")
	id = sent(t, ana.herdctrl("pass", "jan", "--once", "--yes"))
	if out, err := jan.try("take", id, "--yes"); err == nil {
		t.Errorf("the sender skipped the rules of the other person:\n%s", out)
	}
}

func TestRulesAndSettingsByCommand(t *testing.T) {
	t.Parallel()
	ana := people(t, "ana", "jan")[0]
	a := ana.app()
	says(t, ana.herdctrl("rule", "jan", "percent=20%", "when=weekends"), "percent=20", "when=weekends", "per=week")
	says(t, ana.herdctrl("settings", "lend.claude=40", "never=none", "order=codex,claude"), "lend.claude=40", "lend.codex=25", "never=none")
	for _, bad := range [][]string{{"rule", "jan", "percent=0"}, {"rule", "jan", "when=never"}, {"rule", "Jan", "percent=5"}, {"settings", "lend.claude=400"}, {"settings", "lend.claude=NaN"},
		{"settings", "never=gpt"}, {"settings", "lend.claude=5", "colour=red"}, {"settings", "when-out=send"}} {
		if out, err := ana.try(bad...); err == nil {
			t.Errorf("herdctrl %v was accepted:\n%s", bad, out)
		}
	}
	v := a.do(order{Do: "look"})
	if r := v.People[0].Rule; r.Percent != 20 || r.When != "weekends" || v.Settings.Lend["claude"] != 40 || len(v.Settings.Never) > 0 || v.Settings.Order[0] != "codex" || v.Settings.WhenOut != "ask" {
		t.Errorf("the app has %+v and %+v", r, v.Settings)
	}
	says(t, ana.herdctrl("settings", "when-out=send", "--yes"), "when-out=send")
}

func TestTasksSaysWhereEachOneIs(t *testing.T) {
	both(t, func(t *testing.T) {
		ps := people(t, "ana", "jan")
		ana, jan := ps[0], ps[1]
		out, err := ana.try("tasks")
		if err == nil {
			t.Error("without the app nothing can be known")
		}
		says(t, out, "not running")
		for _, p := range ps {
			p.app().adds()
		}
		says(t, ana.herdctrl("tasks"), "Nothing is open.")
		id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
		says(t, ana.herdctrl("tasks"), id, "Build the login page", "jan has not answered yet", "withdraw "+id)
		says(t, jan.herdctrl("tasks"), "ana asks for your help", "10% of your Claude week", "take "+id)
		jan.agentDoes(finishes)
		jan.herdctrl("take", id, "--yes")
		says(t, ana.herdctrl("tasks"), "jan finished it", "back "+id)
		says(t, jan.herdctrl("tasks"), "You sent the result to ana")
	})
}

// A person who passes a task on early may still reach the limit in the same session. It is with a teammate by then.
func TestMyNextAgentLeavesWhatATeammateHas(t *testing.T) {
	t.Parallel()
	ana := people(t, "ana", "jan")[0]
	a := ana.app()
	a.do(order{Do: "add project", Path: ana.checkout})
	ana.herdctrl("pass", "jan", "--yes")
	ana.session("s1", human("Build the login page"), limitHitAt(time.Now().Add(time.Second), time.Now().Add(48*time.Hour)))
	ana.uses("claude", "100")
	for _, task := range a.do(order{Do: "look"}).Tasks {
		if task.State == "next" || task.State == "going" {
			t.Errorf("two agents work on it: %+v", task)
		}
	}
}

func TestTheSkillComesAndGoes(t *testing.T) {
	t.Parallel()
	ana := people(t, "ana", "jan")[0]
	file := filepath.Join(ana.dir, "claude", "skills", "herdctrl", "SKILL.md")
	a := ana.app()
	if v := a.do(order{Do: "skill", On: true}); !v.Skill {
		t.Error("the app does not show the skill")
	}
	text, _ := os.ReadFile(file)
	says(t, string(text), "name: herdctrl", "Run herdctrl as `"+os.Args[0]+"`")
	silent(t, string(text), "{{")
	if exists(filepath.Join(ana.dir, "codex")) {
		t.Error("it made a folder for an agent that is not used here")
	}
	a.stop()
	if err := os.WriteFile(file, []byte("from an older version"), 0o600); err != nil {
		t.Fatal(err)
	}
	a = ana.app()
	if text, _ := os.ReadFile(file); string(text) == "from an older version" {
		t.Error("an update leaves the old skill")
	}
	ana.herdctrl("skill", "off")
	if exists(file) || a.do(order{Do: "look"}).Skill {
		t.Error("the skill is still there")
	}
}
