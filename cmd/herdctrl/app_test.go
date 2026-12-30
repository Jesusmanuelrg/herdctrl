package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

type shown struct {
	View
	Said, Message, Patch, ID, Link, Summary, Note, Seen, Kind string
	Files, Risky                                              []string
}

type running struct {
	p        *person
	url, key string
	quit     func() // as when the Mac app quits
	stop     func() // quits, and waits for the end
}

// app starts the real server, the way the Mac app does.
func (p *person) app() *running {
	p.t.Helper()
	r := p.opens("HERDCTRL_PARENT=1")
	r.do(order{Do: "look"})
	return r
}

func (p *person) opens(env ...string) *running {
	p.t.Helper()
	cmd := exec.Command(os.Args[0], "app", "--open=false")
	cmd.Dir, cmd.Env = p.checkout, append(append(append(os.Environ(), p.env...), "HERDCTRL_AS_COMMAND=1", "SHELL="), env...)
	var wrong bytes.Buffer
	cmd.Stderr = &wrong
	in, err1 := cmd.StdinPipe()
	out, err2 := cmd.StdoutPipe()
	if err := errors.Join(err1, err2, cmd.Start()); err != nil {
		p.t.Fatal(err)
	}
	lines := bufio.NewReader(out)
	line, err := lines.ReadString('\n')
	url, key, ok := strings.Cut(strings.TrimSpace(line), "/#")
	if err != nil || !ok {
		p.t.Fatalf("no address: %q", line)
	}
	go func() { _, _ = lines.WriteTo(&bytes.Buffer{}) }()
	r := &running{p: p, url: url, key: key, quit: func() { in.Close() }}
	r.stop = sync.OnceFunc(func() {
		r.quit()
		if len(env) == 0 { // Without a parent, only the person ends it.
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		} else if err := cmd.Wait(); err != nil {
			p.t.Errorf("the app did not stop by itself: %v %.3000s", err, wrong.String())
		}
	})
	p.t.Cleanup(r.stop)
	return r
}

func (r *running) post(o order, into any) (status int) {
	r.p.t.Helper()
	body, _ := json.Marshal(o)
	q, _ := http.NewRequest("POST", r.url+"/do", bytes.NewReader(body))
	q.Header.Set("X-Herdctrl-Key", r.key)
	res, err := http.DefaultClient.Do(q)
	if err != nil {
		r.p.t.Fatal(err)
	}
	defer res.Body.Close()
	if err := json.NewDecoder(res.Body).Decode(into); err != nil {
		r.p.t.Fatal(err)
	}
	return res.StatusCode
}

func (r *running) ask(o order) (got shown, problem string) {
	r.p.t.Helper()
	if r.post(o, &got) != 200 {
		problem = got.Problem
	}
	return got, problem
}

// list asks for an answer that is not a view.
func (r *running) list(o order, into any) {
	r.p.t.Helper()
	if status := r.post(o, into); status != 200 {
		r.p.t.Fatalf("%s: %d", o.Do, status)
	}
}

func (r *running) do(o order) shown {
	r.p.t.Helper()
	got, problem := r.ask(o)
	if problem != "" {
		r.p.t.Fatalf("%s: %s: %s", r.p.name, o.Do, problem)
	}
	for _, p := range got.Projects {
		if p.Problem != "" {
			r.p.t.Errorf("%s: %s: %s", r.p.name, p.Name, p.Problem)
		}
	}
	return got
}

// adds adds this person's checkout, and looks until tasks can go over the line, if there is one.
func (r *running) adds() {
	r.p.t.Helper()
	r.do(order{Do: "add project", Path: r.p.checkout})
	if r.p.wire != nil {
		eventually(r.p.t, r.p.name+" on the line", func() bool { _, _ = r.ask(order{Do: "look"}); return r.p.wire.carries(r.p) })
	}
}

func (r *running) task(state string) MyTask {
	r.p.t.Helper()
	v := r.do(order{Do: "look"})
	if len(v.Tasks) != 1 || v.Tasks[0].State != state {
		r.p.t.Fatalf("wanted one task that is %s, got %+v", state, v.Tasks)
	}
	return v.Tasks[0]
}

func limitHitAt(at time.Time, resets time.Time) map[string]any {
	return map[string]any{"type": "assistant", "isApiErrorMessage": true, "timestamp": at.UTC().Format(time.RFC3339),
		"apiErrorParams": map[string]any{"rate_limit_info": map[string]any{"status": "rejected", "rateLimitType": "seven_day", "resetsAt": resets.Unix()}}}
}

func (p *person) runsOut(resets time.Time) {
	p.session("s1", map[string]any{"cwd": p.checkout}, human("Build the login page"), agentSays("The form is done"), limitHitAt(time.Now(), resets))
}

func TestAppCarriesATaskThereAndBack(t *testing.T) {
	both(t, func(t *testing.T) {
		ps := people(t, "ana", "jan")
		ana, jan := ps[0], ps[1]
		ana.uses("codex", "100") // so the task goes to a teammate and not to ana's own Codex
		a, j := ana.app(), jan.app()
		a.adds()
		j.do(order{Do: "add project", Path: filepath.Join(jan.checkout, ".git", "..")})
		j.adds() // It is the same.
		if v := a.do(order{Do: "look"}); len(v.Tasks) != 0 || v.Agents[0].Percent != 10 {
			t.Fatalf("a session that did not stop is listed, or the usage is wrong: %+v", v)
		}

		ana.runsOut(time.Now().Add(2 * time.Second))
		stopped := a.task("stopped")
		same := order{Do: "preview", Project: stopped.Project, Session: stopped.Session, Person: "jan", Note: "mind the form"}
		preview := a.do(same)
		says(t, preview.Message, "Build the login page", "mind the form")
		says(t, preview.Patch, "+unstaged")
		same.Do, same.ID = "pass", preview.ID
		ana.write("app.txt", "changed after the preview\n")
		if _, problem := a.ask(same); !strings.Contains(problem, "changed since") {
			t.Errorf("something that was not shown was sent: %q", problem)
		}
		ana.write("app.txt", "one\nstaged\nunstaged\n")
		a.do(same)
		id := a.task("asked").ID

		v := j.do(order{Do: "look"})
		if len(v.Requests) != 1 || v.Requests[0].State != "new" || v.Requests[0].Left != 10 || v.Alerts[0].Title != "ana ran out and asks for your help" {
			t.Fatalf("jan sees %+v %+v", v.Requests, v.Alerts)
		}
		asked := j.do(order{Do: "show", ID: id, Project: jan.checkout})
		says(t, asked.Message, "mind the form")
		j.do(order{Do: "take", ID: id, Project: jan.checkout, Seen: strings.Repeat("0", 64)})
		if v := j.do(order{Do: "look"}); v.Requests[0].State != "new" {
			t.Error("it started a task that was not shown")
		}
		j.do(order{Do: "take", ID: id, Project: jan.checkout, Seen: asked.Seen})
		if at := a.task("taken"); at.Person != "jan" {
			t.Errorf("taken by %s", at.Person)
		}
		jan.agentDoes(finishes)
		says(t, jan.herdctrl("take", id, "--yes"), "Sent.")

		back := a.task("back")
		says(t, back.Note, "tests pass")
		result := a.do(order{Do: "show", Mine: true, ID: id, Project: ana.checkout})
		says(t, result.Patch, "+finished")
		says(t, result.Note, "tests pass")
		says(t, a.do(order{Do: "back", ID: id, Project: ana.checkout, Seen: result.Seen}).Said, "Applied")
		if ana.read("added.txt") != "new\n" {
			t.Error("the result is not in the files")
		}
		if left := ana.tasks(); len(left) > 0 {
			t.Errorf("the box stayed: %s", left)
		}
		eventually(t, "ready after the reset", func() bool { return a.task("applied").Ready })
		if v := a.do(order{Do: "continue", ID: id}); len(v.Tasks) != 0 {
			t.Errorf("still listed: %+v", v.Tasks)
		}
		log, _ := os.ReadFile(filepath.Join(ana.dir, "log"))
		says(t, string(log), "--resume\ns1\n", "already in this folder", "tests pass", ana.checkout)
		if v := j.do(order{Do: "look"}); len(v.Requests) != 0 {
			t.Errorf("jan still sees %+v", v.Requests)
		}
	})
}

func TestTasksGoByThemselvesToTheNextPerson(t *testing.T) {
	both(t, func(t *testing.T) {
		ps := people(t, "ana", "jan", "eve", "kim")
		ana, jan, eve, kim := ps[0], ps[1], ps[2], ps[3]
		for _, p := range []*person{kim, eve} {
			ana.knows(p)
			p.knows(ana)
		}
		ana.uses("codex", "100")
		a, j := ana.app(), jan.app()
		a.do(order{Do: "rule", Person: "kim", Rule: &Rule{Offer: "ask", Percent: 10, Per: "week", When: "any", Skip: true}})
		j.do(order{Do: "rule", Person: "ana", Rule: &Rule{Offer: "never", Percent: 10, Per: "week", When: "any"}})
		j.adds()
		a.adds()
		a.do(order{Do: "settings", Settings: &Settings{Name: "ana", WhenOut: "send", WhenReset: "ask"}})
		ana.runsOut(time.Now().Add(48 * time.Hour))

		if got := a.task("asked"); got.Person != "jan" {
			t.Fatalf("first asked %s", got.Person)
		}
		if v := j.do(order{Do: "look"}); len(v.Requests) != 0 {
			t.Errorf("jan chose never and still sees %+v", v.Requests)
		}
		next := a.task("asked")
		if next.Person != "eve" {
			t.Fatalf("then asked %s", next.Person)
		}
		a.do(order{Do: "withdraw", ID: next.ID})
		a.task("stopped") // Taken back by hand, so it goes to nobody else.
		a.task("stopped")
		says(t, eve.herdctrl("take", "--yes"), "Nothing to take")
	})
}

func TestAFiveHourLimitSendsATaskOnlyWhenISaidSo(t *testing.T) {
	t.Parallel()
	ps := people(t, "ana", "jan", "eve")
	ana, jan, eve := ps[0], ps[1], ps[2]
	ana.knows(eve)
	eve.knows(ana)
	ana.uses("codex", "100")
	stops := func(resets time.Duration) {
		hit := limitHitAt(time.Now(), time.Now().Add(resets))
		hit["apiErrorParams"].(map[string]any)["rate_limit_info"].(map[string]any)["rateLimitType"] = "five_hour"
		ana.session("s1", map[string]any{"cwd": ana.checkout}, human("Build the login page"), hit)
	}
	a, j := ana.app(), jan.app()
	a.do(order{Do: "settings", Settings: &Settings{Name: "ana", WhenOut: "send", WhenReset: "ask"}})
	stops(3 * time.Hour)
	a.do(order{Do: "add project", Path: ana.checkout})
	a.task("stopped")
	stops(40 * time.Minute)
	says(t, ana.herdctrl("settings", "when-limit=any"), "when-limit=any")
	a.task("stopped") // It resets too soon to be worth it.
	stops(3 * time.Hour)
	asked := a.task("asked")
	if asked.Person != "jan" {
		t.Fatalf("asked %s", asked.Person)
	}

	// The limit resets, and then jan says no. Ana can go on without anybody, so eve is not asked.
	h, err := ana.loaded().handoff(asked.ID)
	if err != nil {
		t.Fatal(err)
	}
	h.Resets = time.Now().Add(-time.Minute)
	if err := ana.loaded().saveHandoff(h); err != nil {
		t.Fatal(err)
	}
	j.do(order{Do: "rule", Person: "ana", Rule: &Rule{Offer: "never", Percent: 10, Per: "week", When: "any"}})
	j.do(order{Do: "add project", Path: jan.checkout})
	j.do(order{Do: "look"})
	a.task("declined")
	if got := a.task("declined"); got.Person != "jan" {
		t.Errorf("then asked %s", got.Person)
	}
}

func TestATakerStopsAtTheLimit(t *testing.T) {
	both(t, func(t *testing.T) {
		ps := people(t, "ana", "jan")
		ana, jan := ps[0], ps[1]
		ana.herdctrl("pass", "jan", "--yes")
		jan.env = append(jan.env, "HERDCTRL_METER_EVERY=50ms")
		jan.agentDoes(`echo half > half.txt; echo 21 > "$AGENT_USAGE"; exec sleep 600`)
		says(t, jan.herdctrl("take", "--yes"), "up to 10% of your Claude week", "Stopped, because", "Not finished", "Sent.")
		ana.brings()
		if ana.read("half.txt") != "half\n" {
			t.Error("the part that was done did not come back")
		}
		ana.write("app.txt", "a second task\n")
		ana.herdctrl("pass", "jan", "--yes")
		if out, err := jan.try("take", "--with", "claude", "--yes"); err == nil || !strings.Contains(out, "ana has used the 10% you offer per week") {
			t.Errorf("a person who used up their part got more:\n%s", out)
		}
		jan.agentDoes("true")
		says(t, jan.herdctrl("take", "--yes"), "Codex week") // The next agent in order has room.
	})
}

func TestATaskThatWasTakenBack(t *testing.T) {
	both(t, func(t *testing.T) {
		ps := people(t, "ana", "jan")
		ana, jan := ps[0], ps[1]
		id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
		jan.agentDoes(finishes + "\ncd '" + ana.checkout + "' && HERDCTRL_HOME='" + filepath.Join(ana.dir, "herdctrl") + "' HERDCTRL_AS_COMMAND=1 '" + os.Args[0] + "' withdraw " + id)
		out, err := jan.try("take", "--yes")
		if err == nil {
			t.Errorf("a result was accepted after the task was taken back:\n%s", out)
		}
		says(t, out, "may have taken the task back", "Your work is kept")
		says(t, ana.brings(), "Nothing to bring back")

		// The same task can go out again, and a result that has arrived cannot be thrown away.
		if again := sent(t, ana.herdctrl("pass", "jan", "--yes")); again != id {
			t.Errorf("sent as %s and then as %s", id, again)
		}
		jan.agentDoes("true")
		says(t, jan.herdctrl("take", "--yes"), "Sent.")
		if out, err := ana.try("withdraw", id); err == nil {
			t.Errorf("a finished result was thrown away:\n%s", out)
		}
		says(t, ana.brings(), "Applied")
	})
}

// Not parallel: the look runs in this process, with jan's environment and a shorter wait for remotes.
func TestRemotesThatDoNotAnswer(t *testing.T) {
	ps := people(t, "ana", "jan")
	ana, jan := ps[0], ps[1]
	sent(t, ana.herdctrl("pass", "jan", "--yes"))
	remoteLimit = 5 * time.Second
	t.Cleanup(func() { remoteLimit = 20 * time.Second })
	// Two more projects are on a network that is not here, as when the VPN is off.
	jan.write("../ssh", "#!/bin/sh\ntouch \"$0.$$\"\nexec sleep 60\n")
	if err := os.Chmod(filepath.Join(jan.dir, "ssh"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, kv := range append(jan.env, "GIT_SSH_COMMAND="+filepath.Join(jan.dir, "ssh")) {
		name, value, _ := strings.Cut(kv, "=")
		t.Setenv(name, value)
	}
	a, err := load(true)
	if err != nil {
		t.Fatal(err)
	}
	var far []string
	for _, name := range []string{"one", "two"} {
		far = append(far, filepath.Join(jan.dir, name))
		jan.git("init", "-q", far[len(far)-1])
		jan.git("-C", far[len(far)-1], "remote", "add", "origin", "ssh://git@vpn.invalid/acme/"+name+".git")
	}
	for _, path := range append([]string{jan.checkout}, far...) {
		if err := a.addProject(path); err != nil {
			t.Fatal(err)
		}
	}
	var w watcher
	look := func(now time.Time) (took time.Duration, silent int) {
		start := time.Now()
		v, err := w.look(now, false)
		for _, p := range v.Projects {
			if p.Problem != "" {
				silent++
			}
		}
		if err != nil || len(v.Requests) != 1 {
			t.Fatalf("jan sees %+v in %+v: %v", v.Requests, v.Projects, err)
		}
		return time.Since(start), silent
	}
	now := time.Now()
	// Both remotes are asked at once, the second before the first is given up, and the next look does not ask them again.
	for i := range 2 {
		if _, silent := look(now); silent != 2 {
			t.Fatalf("in look %d, %d projects had a problem", i+1, silent)
		}
		asked, _ := filepath.Glob(filepath.Join(jan.dir, "ssh.*"))
		if len(asked) != 2 {
			t.Fatalf("after look %d they were asked %d times", i+1, len(asked))
		}
		one, err1 := os.Stat(asked[0])
		two, err2 := os.Stat(asked[1])
		if err := errors.Join(err1, err2); err != nil || two.ModTime().Sub(one.ModTime()).Abs() >= remoteLimit {
			t.Fatalf("one after the other: %v", err)
		}
	}
	// A remote that answers again is seen again, and no look waits for the other one, which would take a minute.
	jan.git("-C", far[0], "remote", "set-url", "origin", filepath.Join(filepath.Dir(jan.dir), "remote.git"))
	later := now.Add(askAgain + time.Minute)
	eventually(t, "seen again", func() bool {
		took, silent := look(later)
		if took > 30*time.Second {
			t.Fatalf("a look waited %v for a remote", took)
		}
		return silent == 1
	})
}

func TestAppSuggestsRecentProjects(t *testing.T) {
	t.Parallel()
	ana := people(t, "ana", "jan")[0]
	ana.session("s2", map[string]any{"cwd": ana.checkout}, human("Fix the page"), agentSays("Done"))
	a := ana.app()
	var got []Project
	a.list(order{Do: "suggest"}, &got)
	if len(got) != 1 || got[0].Path != ana.checkout || got[0].Host != "github.com" || got[0].Owner != "acme" || len(got[0].Agents) != 1 || got[0].Agents[0] != "claude" {
		t.Fatalf("suggested %+v", got)
	}
	a.do(order{Do: "add project", Path: ana.checkout})
	if a.list(order{Do: "suggest"}, &got); len(got) != 0 {
		t.Errorf("an added project is still suggested: %+v", got)
	}
}

// Claude Code alone can take half a minute to say how much is left, and nobody should look at an empty window for that.
func TestTheAppShowsWhatItKnowsAtOnce(t *testing.T) {
	t.Parallel()
	ana := people(t, "ana", "jan")[0]
	first := ana.app()
	first.do(order{Do: "add project", Path: ana.checkout})
	first.stop()
	slow := filepath.Join(ana.dir, "claude", "slow")
	if err := os.WriteFile(slow, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	r := ana.opens("HERDCTRL_PARENT=1")
	view := func() (v View) {
		q, _ := http.NewRequest("GET", r.url+"/view", nil)
		q.Header.Set("X-Herdctrl-Key", r.key)
		res, err := http.DefaultClient.Do(q)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if err := json.NewDecoder(res.Body).Decode(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	of := func(v View, name string) AgentView {
		i := slices.IndexFunc(v.Agents, func(a AgentView) bool { return a.Agent == name })
		if i < 0 {
			t.Fatalf("%s is not there: %+v", name, v.Agents)
		}
		return v.Agents[i]
	}
	if v := view(); !v.Looking || !of(v, "claude").Looking || len(v.Projects) != 1 || v.Projects[0].Owner != "acme" || len(v.People) != 1 {
		t.Fatalf("at first it shows %+v", v)
	}
	eventually(t, "an answer of codex", func() bool { return !of(view(), "codex").Looking })
	if v := view(); !v.Looking || !of(v, "claude").Looking || of(v, "codex").Percent != 10 {
		t.Errorf("codex waits for claude: %+v", v.Agents)
	}
	if err := os.Remove(slow); err != nil {
		t.Fatal(err)
	}
	eventually(t, "done with the look", func() bool { return !view().Looking })
	if v := view(); of(v, "claude").Looking || of(v, "claude").Percent != 10 || v.Checked.IsZero() {
		t.Errorf("then it shows %+v", v)
	}
}

func TestOnlyTheAppReachesTheApp(t *testing.T) {
	t.Parallel()
	a := people(t, "ana", "jan")[0].app()
	for name, change := range map[string]func(*http.Request){
		"no key":       func(q *http.Request) { q.Header.Del("X-Herdctrl-Key") },
		"wrong key":    func(q *http.Request) { q.Header.Set("X-Herdctrl-Key", a.key[:len(a.key)-1]+"x") },
		"another host": func(q *http.Request) { q.Host = "evil.example" },
	} {
		q, _ := http.NewRequest("GET", a.url+"/view", nil)
		q.Header.Set("X-Herdctrl-Key", a.key)
		change(q)
		res, err := http.DefaultClient.Do(q)
		if err != nil || res.StatusCode != 404 {
			t.Errorf("%s: %v %v", name, res, err)
		}
	}
	says(t, a.p.herdctrl("app", "--open=false"), a.url+"/#"+a.key) // A second one points to the first.
	if _, problem := a.ask(order{Do: "preview join", Link: "hello"}); !strings.Contains(problem, "not a herdctrl invitation") {
		t.Errorf("got %q", problem)
	}
	for _, bad := range []Settings{{Name: "ana", Lend: map[string]float64{"claude": 101}, WhenOut: "ask", WhenReset: "ask"},
		{Name: "a b", WhenOut: "ask", WhenReset: "ask"}, {Name: "ana", Lend: map[string]float64{"gravity": 5}, WhenOut: "ask", WhenReset: "ask"},
		{Name: "ana", Order: []string{"claude", "claude"}, WhenOut: "ask", WhenReset: "ask"}} {
		if _, problem := a.ask(order{Do: "settings", Settings: &bad}); problem == "" {
			t.Errorf("saved %+v", bad)
		}
	}
}

func TestAllowance(t *testing.T) {
	t.Parallel()
	saturday := time.Date(2026, 12, 19, 12, 0, 0, 0, time.Local)
	reset := saturday.Add(72 * time.Hour)
	ana, kim := "ana-key", "kim-key"
	lent := []Loan{
		{Person: ana, Agent: "claude", Began: saturday.Add(-time.Hour), Resets: reset, Used: 4},
		{Person: ana, Agent: "claude", Began: saturday.Add(-30 * time.Hour), Resets: reset.Add(time.Second), Used: 5},
		{Person: kim, Agent: "claude", Began: saturday, Resets: reset, Used: 8},
		{Person: ana, Agent: "codex", Began: saturday, Resets: reset, Used: 50},
		{Person: ana, Agent: "claude", Began: saturday, Resets: reset.Add(-7 * 24 * time.Hour), Used: 50},
	}
	for i, c := range []struct {
		rule   Rule
		total  float64
		used   float64
		now    time.Time
		resets time.Time
		want   float64
	}{
		{Rule{}, 30, 0, saturday, reset, 1},
		{Rule{Percent: 20}, 30, 0, saturday, reset, 11},
		{Rule{Percent: 20}, 19, 0, saturday, reset, 2},
		{Rule{Percent: 20}, 17, 0, saturday, reset, 0},
		{Rule{Percent: 20}, 30, 97, saturday, reset, 3},
		{Rule{Percent: 20}, 30, 100, saturday, reset, 0},
		{Rule{Percent: 9}, 30, 0, saturday, reset, 0},
		{Rule{Percent: 10, Per: "day"}, 30, 0, saturday, reset, 6},
		{Rule{Offer: "never", Percent: 20}, 30, 0, saturday, reset, 0},
		{Rule{Percent: 20, When: "weekends"}, 30, 0, saturday, reset, 11},
		{Rule{Percent: 20, When: "weekends"}, 30, 0, saturday.Add(48 * time.Hour), reset, 0},
		{Rule{Percent: 20, When: "last-day"}, 30, 0, saturday, reset, 0},
		{Rule{Percent: 20, When: "last-day"}, 30, 0, reset.Add(-23 * time.Hour), reset, 11},
		{Rule{Percent: 20, When: "last-day"}, 30, 0, reset.Add(-23 * time.Hour), time.Time{}, 0},
	} {
		got, why := allowance(Person{Name: "ana", Key: ana, Rule: c.rule.filled()}, Settings{Lend: map[string]float64{"claude": c.total}}, Usage{Agent: "claude", Percent: c.used, Resets: c.resets}, lent, c.now)
		if got != c.want || (got == 0) != (why != "") {
			t.Errorf("case %d: %g (%s), wanted %g", i, got, why, c.want)
		}
	}
}

func TestOnlyOneTaskPerCheckoutGoesByItself(t *testing.T) {
	t.Parallel()
	ps := people(t, "ana", "jan")
	ana := ps[0]
	ana.uses("codex", "100")
	a := ana.app()
	a.do(order{Do: "settings", Settings: &Settings{Name: "ana", WhenOut: "send", WhenReset: "ask"}})
	resets := time.Now().Add(48 * time.Hour)
	for _, id := range []string{"s1", "s2"} {
		ana.session(id, map[string]any{"cwd": ana.checkout}, human("Task "+id), agentSays("half done"), limitHitAt(time.Now(), resets))
	}
	a.do(order{Do: "add project", Path: ana.checkout})
	states := map[string]int{}
	for range 2 {
		states = map[string]int{}
		for _, task := range a.do(order{Do: "look"}).Tasks {
			states[task.State]++
		}
	}
	if states["asked"] != 1 || states["stopped"] != 1 {
		t.Errorf("states: %v", states)
	}
}

// A remote that hangs must not freeze the settings, and the app must come back after quit and reopen.
func TestSlowRemote(t *testing.T) {
	t.Parallel()
	ana := people(t, "ana", "jan")[0]
	ana.git("remote", "set-url", "origin", "ssh://git.invalid/app.git")
	ana.env = append(ana.env, "GIT_SSH_COMMAND=sh -c 'sleep 30'")
	first := ana.opens("HERDCTRL_PARENT=1")
	began := time.Now()
	first.do(order{Do: "add project", Path: ana.checkout})
	v := first.do(order{Do: "rule", Person: "jan", Rule: &Rule{Offer: "ask", Percent: 5, Per: "week", When: "any"}})
	if took := time.Since(began); took > 15*time.Second || // The remote would hold it for 20.
		v.People[0].Rule.Percent != 5 || len(v.Projects) != 1 {
		t.Errorf("after %s: %+v", took, v)
	}
	first.quit()
	second := ana.opens("HERDCTRL_PARENT=1")
	if second.url == first.url {
		t.Error("the reopened app got the address of the one that was stopping")
	}
	second.do(order{Do: "rule", Person: "jan", Rule: &Rule{Offer: "ask", Percent: 6, Per: "week", When: "any"}})
}

func TestThePageRunsOnlyItsOwnScript(t *testing.T) {
	t.Parallel()
	res, err := http.Get(people(t, "ana", "jan")[0].app().url + "/")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	_, scripts, _ := strings.Cut(res.Header.Get("Content-Security-Policy"), "script-src ")
	scripts, _, _ = strings.Cut(scripts, ";")
	for _, from := range strings.Fields(scripts) {
		if !strings.HasPrefix(from, "'sha256-") {
			t.Errorf("the page may run scripts from %s", from)
		}
	}
	if scripts == "" {
		t.Error("the page may run any script")
	}
}

// The page finds the parts of a message by their headings, and offers the agents and models by name.
func TestThePageKnowsWhatHerdctrlSends(t *testing.T) {
	t.Parallel()
	s := Session{Title: "t", Requests: []string{"one", "two"}, Waiting: []string{"three"}, Messages: []string{"m"}, Actions: []string{"a"}, Summary: "s"}
	headings := regexp.MustCompile(`(?m)^#{2,3} (.+)$`).FindAllStringSubmatch(render(s, "note", nil, nil), -1)
	known := regexp.MustCompile(`const HEADING = /\^#\{2,3\} \((.*)\)\$/`).FindSubmatch(page)
	if len(headings) < 11 || known == nil {
		t.Fatalf("%d headings, the page has %q", len(headings), known)
	}
	for _, h := range headings {
		if !slices.Contains(strings.Split(string(known[1]), "|"), h[1]) {
			t.Errorf("the page does not know %q", h[1])
		}
	}
	models, _ := json.Marshal(claudeModels)
	names, _ := json.Marshal(agentNames)
	for _, list := range []string{"MODELS = " + string(models), string(names) + ".filter"} {
		if !strings.Contains(strings.ReplaceAll(string(page), `", "`, `","`), list) {
			t.Errorf("the page does not have %s", list)
		}
	}
	for _, k := range slices.Concat((&Settings{}).knobs(), (&Rule{}).knobs()) {
		for _, word := range k.words {
			if !strings.Contains(string(page), `["`+word+`", "`) {
				t.Errorf("the page does not offer %s for %s", word, k.name)
			}
		}
	}
	for _, m := range regexp.MustCompile(`Do: (?:\w+ \? "([^"]+)" : )?"([^"]+)"`).FindAllSubmatch(page, -1) {
		for _, name := range m[1:] {
			if _, ok := orders[string(name)]; !ok && len(name) > 0 {
				t.Errorf("the page asks for %q, which herdctrl does not know", name)
			}
		}
	}
}

func TestTheAppNoticesALimitAtOnce(t *testing.T) {
	t.Parallel()
	ana := people(t, "ana", "jan")[0]
	ana.session("s1", map[string]any{"cwd": ana.checkout}, human("Build the login page"), agentSays("The form is done"))
	r := ana.app()
	if v := r.do(order{Do: "add project", Path: ana.checkout}); len(v.Tasks) != 0 {
		t.Fatalf("a session that did not stop is listed: %+v", v.Tasks)
	}
	r.do(order{Do: "look"})
	ana.runsOut(time.Now().Add(time.Hour))
	eventually(t, "noticed", func() bool { return len(r.view().Tasks) == 1 })
}

// An agent that I install while herdctrl runs has its own name at once, and says how much is left at the next measure.
func TestAnAgentInstalledSinceTheLastMeasure(t *testing.T) {
	t.Parallel()
	ana := people(t, "ana", "jan")[0]
	codex := filepath.Join(filepath.Dir(ana.dir), "bin", "codex")
	if err := os.Remove(codex); err != nil {
		t.Fatal(err)
	}
	if real, err := lookAgent("codex"); err == nil {
		t.Skip("herdctrl finds the Codex of this computer, so none is missing: ", real)
	}
	r := ana.app()
	if err := os.WriteFile(codex, []byte(standIn), 0o755); err != nil {
		t.Fatal(err)
	}
	r.do(order{Do: "add project", Path: ana.checkout})
	eventually(t, "it is there", func() bool {
		agents := r.view().Agents
		if slices.ContainsFunc(agents, func(g AgentView) bool { return g.Agent == "" }) {
			t.Fatal("an agent has no name")
		}
		return slices.ContainsFunc(agents, func(g AgentView) bool { return g.Agent == "codex" && g.Looking })
	})
	if g := r.plan("codex"); g.Looking || g.Problem != "" {
		t.Errorf("after a measure: %+v", g)
	}
}
