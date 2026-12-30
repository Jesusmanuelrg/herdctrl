package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The stand-in for muse answers muse usage --json with what a test puts there, and marks every other start.
const museStandIn = `#!/bin/sh
if [ "$*" = "usage --json" ]; then [ "$MUSE_NO_AUTO_UPDATE" = 1 ] && cat "$MUSE_USAGE"; exit; fi
[ "$*" = --version ] && echo "Muse Code 1.5.5 (1.5.5-R11585.1)" && exit
touch "$AGENT_LOG.muse"
printf '%s\n' "$@" > "$AGENT_LOG"
pwd -P >> "$AGENT_LOG"
eval "$AGENT_DOES"
`

func (p *person) hasMuse() {
	p.t.Helper()
	bin := filepath.Join(p.dir, "muse-bin")
	if err := errors.Join(os.MkdirAll(bin, 0o755), os.WriteFile(filepath.Join(bin, "muse"), []byte(museStandIn), 0o755)); err != nil {
		p.t.Fatal(err)
	}
	for i, kv := range p.env {
		if path, ok := strings.CutPrefix(kv, "PATH="); ok {
			p.env[i] = "PATH=" + bin + ":" + path
		}
	}
	p.env = append(p.env, "MUSE_USAGE="+filepath.Join(p.dir, "muse-usage"))
	real, err := os.ReadFile(filepath.Join("testdata", "muse-usage.json"))
	if err != nil {
		p.t.Fatal(err)
	}
	p.museSays(string(real))
}

func (p *person) museSays(usage string) {
	p.t.Helper()
	if err := os.WriteFile(filepath.Join(p.dir, "muse-usage"), []byte(usage), 0o600); err != nil {
		p.t.Fatal(err)
	}
}

func (p *person) museRan() bool { return exists(filepath.Join(p.dir, "log.muse")) }

func (p *person) museFixture(id string, resets time.Time) {
	p.fixture("muse-limit.jsonl", filepath.Join(p.dir, "data", "muse", "sessions", "2026", "12", "20", id, "session.jsonl"), id, resets, resets)
}

func (v shown) agent(name string) *AgentView {
	if i := slices.IndexFunc(v.Agents, func(g AgentView) bool { return g.Agent == name }); i >= 0 {
		return &v.Agents[i]
	}
	return nil
}

const museIdle = `{"schemaVersion":1,"allowance":null,"reason":"server_sent_no_usage","hint":null}`

func TestWhatMuseSaysIsLeft(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	const week, five = `{"usedPercent":59,"resetsAtMs":1798800000000}`, `{"usedPercent":104,"resetsAtMs":1798380000000}`
	answer := func(weekly, window string) string {
		return `{"schemaVersion":1,"allowance":{"tier":"x","window":` + window + `,"weekly":` + weekly + `},"reason":null}`
	}
	for text, want := range map[string]Usage{
		answer(week, five):   {Percent: 59, Resets: time.UnixMilli(1798800000000), Five: 104, FiveResets: time.UnixMilli(1798380000000)},
		answer(week, "null"): {Percent: 59, Resets: time.UnixMilli(1798800000000)},
		answer(week, `{"usedPercent":80,"resetsAtMs":1798300000000}`):    {Percent: 59, Resets: time.UnixMilli(1798800000000)}, // those five hours are over
		answer(`{"usedPercent":100,"resetsAtMs":1798300000000}`, "null"): {Quiet: true},                                        // and so is that week
		museIdle: {Quiet: true},
	} {
		if got, err := parseMuseUsage([]byte(text), now); err != nil || got != want {
			t.Errorf("%s: %+v %v", text, got, err)
		}
	}
	for text, want := range map[string]string{
		"": "newer than it knows", "59%": "newer than it knows", "{}": "newer than it knows", `{"schemaVersion":2,"allowance":null}`: "newer than it knows",
		`{"schemaVersion":1,"allowance":{"weekly":{"usedPercent":"59"}}}`: "newer than it knows",
		answer("null", five): "no weekly limit", answer(`{"resetsAtMs":1798800000000}`, five): "no weekly limit", answer(`{"usedPercent":59}`, five): "no weekly limit",
		`{"schemaVersion":1,"allowance":null,"reason":"api_key"}`: "Meta API key", `{"schemaVersion":1,"allowance":null,"reason":"no_allowance"}`: "no weekly limit",
	} {
		if got, err := parseMuseUsage([]byte(text), now); err == nil || !strings.Contains(err.Error(), want) || got != (Usage{}) {
			t.Errorf("%s: %+v %v", text, got, err)
		}
	}
	full := Usage{Percent: 100, Resets: now.Add(time.Hour)}
	if got := (Usage{Quiet: true}).after(full, now); got != full {
		t.Errorf("a full week was forgotten: %+v", got)
	}
	if got := (Usage{Quiet: true}).after(full, now.Add(2*time.Hour)); !got.Quiet {
		t.Errorf("a week that is over still counts: %+v", got)
	}
}

func TestMuseGoesOnWithMyOwnTask(t *testing.T) {
	t.Parallel()
	ana := people(t, "ana", "jan")[0]
	says(t, ana.herdctrl("usage"), "you're not signed in. Run muse login")
	a := ana.app()
	a.do(order{Do: "settings", Settings: &Settings{Name: "ana", Order: []string{"claude", "muse", "codex"}, WhenOut: "ask", WhenReset: "ask", OwnFirst: true}})
	a.do(order{Do: "add project", Path: ana.checkout})
	if g := a.do(order{Do: "look"}).agent("muse"); g == nil || !g.Out || g.Title != "Muse" {
		t.Fatalf("signed out shown as %+v", g)
	}
	a.stop()

	ana.hasMuse()
	says(t, ana.herdctrl("usage"), "Muse        59% of this week used", "31.5% of these five hours")
	a = ana.app()
	v := a.do(order{Do: "look"})
	if g := v.agent("muse"); g == nil || g.Percent != 59 || g.Five != 31.5 || g.Problem != "" || g.Out || g.Kind != personal {
		t.Fatalf("shown as %+v", g)
	}
	next := func() string {
		t.Helper()
		v := a.do(order{Do: "look"})
		if len(v.Tasks) != 1 {
			t.Fatalf("shown as %+v", v.Tasks)
		}
		return v.Tasks[0].Next
	}
	ana.stops("s1", 2*time.Hour, time.Now().Add(time.Hour)) // too old to go on by itself
	if got := next(); got != "muse" {
		t.Errorf("%q goes on with Muse at 59%%", got)
	}
	ana.museSays("Usage: 59%")
	if g := a.do(order{Do: "look"}).agent("muse"); g.Problem == "" || g.Out || next() != "codex" {
		t.Errorf("an answer that nobody knows is shown as %+v", g)
	}
	ana.museSays(strings.Replace(museFull, "FIVE", "10", 1))
	if got := next(); got != "codex" {
		t.Errorf("%q goes on with a full week of Muse", got)
	}
	ana.museSays(museIdle)
	if got := next(); got != "codex" {
		t.Errorf("%q goes on, and Muse said before that its week is full", got)
	}
	ana.museSays(strings.Replace(museFull, `"usedPercent":100`, `"usedPercent":20`, 1))
	a.do(order{Do: "look"})
	ana.museSays(museIdle)
	if g := a.do(order{Do: "look"}).agent("muse"); !g.Quiet || g.Problem != "" || next() != "muse" {
		t.Errorf("an idle Muse is shown as %+v", g)
	}
	says(t, ana.herdctrl("usage"), "Muse        says how much is left once you use it")

	says(t, a.do(order{Do: "next", Project: ana.checkout, Session: "s1"}).Said, "Muse goes on in your terminal")
	a.task("going")
	log, _ := os.ReadFile(filepath.Join(ana.dir, "log"))
	says(t, string(log), "--contributor-mode\noff\nherdctrl: Claude stopped", "Build the login page", "- app.txt", ana.checkout)
	if !ana.museRan() {
		t.Error("something else started")
	}
}

const museFull = `{"schemaVersion":1,"allowance":{"window":{"usedPercent":FIVE,"resetsAtMs":4070919870000},"weekly":{"usedPercent":100,"resetsAtMs":4071427200000}},"reason":null}`

func TestATaskOfMuseGoesOn(t *testing.T) {
	t.Parallel()
	ana := people(t, "ana", "jan")[0]
	ana.hasMuse()
	ana.agentDoes("true")
	resets := time.Now().Add(3 * time.Hour).Truncate(time.Second)
	ana.museFixture("m1", resets)
	// What a subagent did is no session of mine.
	ana.fixture("muse-limit.jsonl", filepath.Join(ana.dir, "data", "muse", "sessions", "2026", "12", "20", "m1", "subagent", "m2", "session.jsonl"), "m2", resets, resets)
	a := ana.app()
	a.do(order{Do: "settings", Settings: &Settings{Name: "ana", Order: []string{"muse", "claude", "codex"}, WhenOut: "ask", WhenReset: "continue", OwnFirst: true}})
	a.do(order{Do: "add project", Path: ana.checkout})
	v := a.do(order{Do: "look"})
	if len(v.Tasks) != 1 || v.Tasks[0].Agent != "muse" || v.Tasks[0].Session != "m1" || v.Tasks[0].Next != "claude" || !v.Tasks[0].Resets.Equal(resets) || v.Tasks[0].Title != "Fix the reader and add a test" {
		t.Fatalf("shown as %+v", v.Tasks)
	}
	a.task("going")
	log, _ := os.ReadFile(filepath.Join(ana.dir, "log"))
	says(t, string(log), "herdctrl: Muse stopped on this task", "Fix the reader and add a test", "I will write the test first.", ana.checkout)
	if ana.museRan() {
		t.Error("Muse started")
	}
}

func TestATaskOfMuseGoesToATeammate(t *testing.T) {
	t.Parallel()
	ps := people(t, "ana", "jan")
	ana, jan := ps[0], ps[1]
	ana.hasMuse()
	jan.agentDoes(`cp .herdctrl/task.md "$AGENT_LOG.task"`)
	ana.museFixture("m1", time.Now().Add(3*time.Hour))
	a := ana.app()
	a.do(order{Do: "settings", Settings: &Settings{Name: "ana", WhenOut: "send", WhenLimit: "any", WhenReset: "ask"}})
	a.do(order{Do: "add project", Path: ana.checkout})
	got := a.task("asked")
	if got.Agent != "muse" || got.Person != "jan" {
		t.Fatalf("shown as %+v", got)
	}
	jan.herdctrl("take", got.ID, "--yes")
	task, _ := os.ReadFile(filepath.Join(jan.dir, "log.task"))
	says(t, string(task), "Fix the reader and add a test", "I will write the test first.")
	if ana.museRan() {
		t.Error("Muse started")
	}
}

// Muse opens an old session only without a message, so it goes on in a new one that knows the old.
func TestMuseGoesOnAfterItsReset(t *testing.T) {
	t.Parallel()
	ana := people(t, "ana", "jan")[0]
	ana.hasMuse()
	ana.agentDoes("true")
	ana.museFixture("m1", time.Now().Add(-time.Minute))
	a := ana.app()
	a.do(order{Do: "settings", Settings: &Settings{Name: "ana", WhenOut: "ask", WhenReset: "continue"}})
	a.do(order{Do: "add project", Path: ana.checkout})
	a.do(order{Do: "look"})
	a.task("going")
	log, _ := os.ReadFile(filepath.Join(ana.dir, "log"))
	says(t, string(log), "--contributor-mode\noff\nherdctrl: your usage limit has reset", "I will write the test first.")
	silent(t, string(log), "resume")
}

func TestANewAgentJoinsMyOrder(t *testing.T) {
	t.Parallel()
	for _, x := range []struct{ met, order, want []string }{
		{nil, []string{"codex", "claude", "gravity"}, []string{"codex", "claude", "gravity", "muse"}}, // saved before Muse
		{nil, []string{"codex"}, []string{"codex", "muse"}},                                           // what I left out stays out
		{agentNames, []string{"codex"}, []string{"codex"}},
	} {
		s := Settings{Met: x.met, Order: x.order}.filled().meets()
		if !slices.Equal(s.Order, x.want) || !slices.Equal(s.meets().Order, x.want) {
			t.Errorf("%v: %v", x.order, s.Order)
		}
	}
}
