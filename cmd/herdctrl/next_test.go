package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The stand-in for agy answers agy usage --json with a copy of a real answer, and marks every other start.
const gravityStandIn = `#!/bin/sh
if [ "$*" = "usage --json" ]; then cat "$GRAVITY_USAGE"; exit; fi
[ "$*" = --version ] && echo 1.6.4 && exit
touch "$AGENT_LOG.agy"
printf '%s\n' "$@" > "$AGENT_LOG"
pwd -P >> "$AGENT_LOG"
eval "$AGENT_DOES"
case " $* " in *" stream-json "*) cat "$GRAVITY_STREAM" ;; esac
`

func (p *person) hasGravity() {
	p.t.Helper()
	bin := filepath.Join(p.dir, "gravity-bin")
	usage, err := filepath.Abs(filepath.Join("testdata", "agy-usage.json"))
	if err := errors.Join(err, os.MkdirAll(bin, 0o755), os.WriteFile(filepath.Join(bin, "agy"), []byte(gravityStandIn), 0o755)); err != nil {
		p.t.Fatal(err)
	}
	for i, kv := range p.env {
		if path, ok := strings.CutPrefix(kv, "PATH="); ok {
			p.env[i] = "PATH=" + bin + ":" + path
		}
	}
	p.env = append(p.env, "GRAVITY_USAGE="+usage, "GRAVITY_STREAM="+filepath.Join(filepath.Dir(usage), "agy-stream.jsonl"), "HOME="+p.dir)
}

func (p *person) gravityRan() bool {
	_, err := os.Stat(filepath.Join(p.dir, "log.agy"))
	return err == nil
}

// fixture copies a session file shaped like the real ones into place, for this checkout and this time.
func (p *person) fixture(name, path, id string, five, week time.Time) {
	p.t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		p.t.Fatal(err)
	}
	text := strings.NewReplacer("{{at}}", time.Now().UTC().Format(time.RFC3339Nano), "{{micros}}", strconv.FormatInt(time.Now().UnixMicro(), 10), "{{fiveat}}", five.UTC().Format(time.RFC3339), "{{cwd}}", p.checkout, "{{id}}", id,
		"{{five}}", strconv.FormatInt(five.Unix(), 10), "{{week}}", strconv.FormatInt(week.Unix(), 10)).Replace(string(data))
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte(text), 0o644)); err != nil {
		p.t.Fatal(err)
	}
}

func (p *person) codexFixture(name, id string, five, week time.Time) {
	p.fixture(name, filepath.Join(p.dir, "codex", "sessions", "2026", "12", "20", "rollout-2026-12-20T10-00-00-"+id+".jsonl"), id, five, week)
}

func (p *person) runs() int {
	data, _ := os.ReadFile(filepath.Join(p.dir, "runs"))
	return strings.Count(string(data), "\n")
}

func alerted(v shown, title string) bool {
	return slices.ContainsFunc(v.Alerts, func(a Alert) bool { return a.Title == title })
}

func TestMyNextAgentGoesOn(t *testing.T) {
	t.Parallel()
	ana := people(t, "ana", "jan")[0]
	ana.agentDoes(`echo went >> ../runs`)
	a := ana.app()
	a.do(order{Do: "settings", Settings: &Settings{Name: "ana", WhenOut: "ask", WhenReset: "ask", OwnFirst: true}})
	a.do(order{Do: "add project", Path: ana.checkout})
	ana.runsOut(time.Now().Add(time.Hour))

	v := a.do(order{Do: "look"})
	// The look after adding the project may have handed it over already.
	if len(v.Tasks) != 1 || !slices.Contains([]string{"next", "going"}, v.Tasks[0].State) || v.Tasks[0].Next != "codex" || v.Tasks[0].Agent != "claude" {
		t.Fatalf("shown as %+v", v.Tasks)
	}
	if !alerted(v, "Codex goes on where Claude stopped") || alerted(v, "You reached your usage limit. Pass this on?") {
		t.Errorf("alerts: %+v", v.Alerts)
	}
	log, _ := os.ReadFile(filepath.Join(ana.dir, "log"))
	says(t, string(log), "herdctrl: Claude stopped on this task", "# Build the login page", "The form is done", "- app.txt", "- untracked.txt", ana.checkout)
	silent(t, string(log), "--resume", ".herdctrl/task.md")
	id := a.task("going").ID
	if ana.runs() != 1 {
		t.Errorf("Codex started %d times", ana.runs())
	}

	// Neither a restart nor a second try hands the same stop over again.
	a.stop()
	b := ana.app()
	b.do(order{Do: "look"})
	b.task("going")
	if out, err := ana.try("continue", id); err == nil || !strings.Contains(out, "Codex already went on") {
		t.Errorf("went on again:\n%s", out)
	}
	if ana.runs() != 1 {
		t.Errorf("Codex started %d times", ana.runs())
	}
	if v := b.do(order{Do: "close", ID: id}); len(v.Tasks) != 0 {
		t.Errorf("still shown: %+v", v.Tasks)
	}
}

// Codex has room, and a person still comes first.
func TestAPersonComesFirst(t *testing.T) {
	t.Parallel()
	ana := people(t, "ana", "jan")[0]
	ana.agentDoes(`echo went >> ../runs`)
	a := ana.app()
	a.do(order{Do: "add project", Path: ana.checkout})
	ana.runsOut(time.Now().Add(72 * time.Hour))
	v := a.do(order{Do: "look"})
	if len(v.Tasks) != 1 || v.Tasks[0].State != "stopped" || v.Tasks[0].Next != "" || !alerted(v, "You reached your usage limit. Pass this on?") {
		t.Fatalf("shown as %+v, alerts %+v", v.Tasks, v.Alerts)
	}
	a.do(order{Do: "settings", Settings: &Settings{Name: "ana", WhenOut: "send", WhenReset: "ask"}})
	if got := a.task("asked"); got.Person != "jan" {
		t.Errorf("asked %+v", got)
	}
	if ana.runs() != 0 {
		t.Error("Codex started")
	}
}

func TestWhenAllMyAgentsAreOut(t *testing.T) {
	t.Parallel()
	ana := people(t, "ana", "jan")[0]
	a := ana.app()
	a.do(order{Do: "settings", Settings: &Settings{Name: "ana", WhenOut: "ask", WhenReset: "ask", OwnFirst: true}})
	a.do(order{Do: "add project", Path: ana.checkout})
	ana.runsOut(time.Now().Add(time.Hour))
	ana.codexFixture("codex-limit.jsonl", "c1", time.Now().Add(2*time.Hour), time.Now().Add(72*time.Hour))

	// Both report usage left, but each has a session that waits for its reset.
	v := a.do(order{Do: "look"})
	if len(v.Tasks) != 2 || v.Tasks[0].Next != "" || v.Tasks[1].Next != "" {
		t.Fatalf("shown as %+v", v.Tasks)
	}
	if !alerted(v, "You reached your usage limit. Pass this on?") {
		t.Errorf("alerts: %+v", v.Alerts)
	}
}

func TestAntigravityGoesOnWithMyOwnTask(t *testing.T) {
	t.Parallel()
	ana := people(t, "ana", "jan")[0]
	ana.hasGravity()
	says(t, ana.herdctrl("usage"), "Antigravity 59.2% of this week used", "31.6% of these five hours")
	a := ana.app()
	a.do(order{Do: "settings", Settings: &Settings{Name: "ana", Order: []string{"claude", "gravity", "codex"}, WhenOut: "ask", WhenReset: "ask", OwnFirst: true}})
	a.do(order{Do: "add project", Path: ana.checkout})
	v := a.do(order{Do: "look"})
	i := slices.IndexFunc(v.Agents, func(g AgentView) bool { return g.Agent == "gravity" })
	if i < 0 || v.Agents[i].Title != "Antigravity" || v.Agents[i].Percent != 59.2 || v.Agents[i].Five != 31.6 ||
		!v.Agents[i].FiveResets.Equal(time.Date(2099, 1, 1, 3, 24, 30, 0, time.UTC)) {
		t.Fatalf("agents: %+v", v.Agents)
	}

	ana.runsOut(time.Now().Add(time.Hour))
	if v := a.do(order{Do: "look"}); len(v.Tasks) != 1 || v.Tasks[0].Next != "gravity" {
		t.Fatalf("shown as %+v", v.Tasks)
	}
	log, _ := os.ReadFile(filepath.Join(ana.dir, "log"))
	says(t, string(log), "--prompt-interactive\nherdctrl: Claude stopped", "Build the login page", ana.checkout)
}

// The fixtures in testdata are shaped like real records, with their personal content replaced.
func TestRealLimitRecords(t *testing.T) {
	t.Parallel()
	ana := people(t, "ana", "jan")[0]
	five, week := time.Now().Add(2*time.Hour).Truncate(time.Second), time.Now().Add(72*time.Hour).Truncate(time.Second)
	ana.codexFixture("codex-credits.jsonl", "credits", five, week)
	ana.codexFixture("codex-limit.jsonl", "limit", five, week)
	ana.codexFixture("codex-error.jsonl", "error", five, week)
	ana.fixture("claude-limit.jsonl", filepath.Join(ana.dir, "claude", "projects", encoded(ana.checkout), "real.jsonl"), "real", five, week)
	a := ana.app()
	a.do(order{Do: "settings", Settings: &Settings{Name: "ana", WhenOut: "ask", WhenReset: "ask"}})
	a.do(order{Do: "add project", Path: ana.checkout})
	stops := map[string]time.Time{}
	for _, task := range a.do(order{Do: "look"}).Tasks {
		stops[task.Session] = task.Resets
	}
	// At 100% of five hours with credits, Codex still answered, so that session did not stop.
	for session, resets := range map[string]time.Time{"limit": five, "error": week, "real": week} {
		if !stops[session].Equal(resets) {
			t.Errorf("%s: stopped until %v, wanted %v", session, stops[session], resets)
		}
	}
	if len(stops) != 3 {
		t.Errorf("stopped: %v", stops)
	}
	says(t, ana.herdctrl("pass", "jan", "--session", "limit"), "Fix the parser", "Go on", "Parser half fixed")
}

// This limit is of one model, and Claude Code goes on with another.
func TestALimitOfOneModelIsNoStop(t *testing.T) {
	t.Parallel()
	for kind, stops := range map[string]bool{"seven_day": true, "five_hour": true, "seven_day_overage_included": false} {
		s, err := parseClaude(strings.NewReader(`{"type":"user","turnOrigin":"human","message":{"content":"Go"}}
{"type":"assistant","isApiErrorMessage":true,"timestamp":"2026-12-26T10:00:00Z","apiErrorParams":{"rate_limit_info":{"status":"rejected","rateLimitType":"` + kind + `","resetsAt":4070908800}}}`))
		if err != nil || (s.Stop != nil) != stops {
			t.Errorf("%s: %+v %v", kind, s.Stop, err)
		}
	}
}
