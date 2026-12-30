package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// unlock opens the lock of these agents, separated by commas, in one process of a test. No code outside the tests can.
func unlock(names string) {
	for name := range strings.SplitSeq(names, ",") {
		if a, ok := agents[name]; ok {
			a.lends = true
			agents[name] = a
		}
	}
}

func put(t *testing.T, path, text string) {
	t.Helper()
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(text), 0o600)); err != nil {
		t.Fatal(err)
	}
}

// Nothing that a person, a file, the environment or the site can say opens the lock. On the day a maker allows it, this
// changes with it.
func TestNothingOpensTheLock(t *testing.T) {
	t.Parallel()
	ana, jan, _, j := autopilots(t, `echo went >> "${AGENT_LOG%/log}/runs"`, "TEST_LENDS=", "HERDCTRL_LENDS=gravity,muse", "HERDCTRL_LEND_GRAVITY=50", "HERDCTRL_LEND_MUSE=50")
	if out := jan.herdctrl("settings"); strings.Contains(out, "lend.gravity") || strings.Contains(out, "lend.muse") {
		t.Errorf("the settings offer it:\n%s", out)
	}
	j.lets("ana", "ask") // Claude may lend, and must not start before the order below leaves it out.
	id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
	file := filepath.Join(jan.dir, "herdctrl", "settings.json")
	mine, err := os.ReadFile(file)
	all := map[string]any{}
	if err := errors.Join(err, json.Unmarshal(mine, &all)); err != nil {
		t.Fatal(err)
	}
	all["Order"], all["Lend"] = []string{"gravity", "muse"}, map[string]any{"gravity": 100, "muse": 100}
	edited, _ := json.Marshal(all)
	put(t, file, string(edited))
	if out, err := jan.try("take", id, "--yes"); err == nil || !strings.Contains(out, "Muse never does") {
		t.Errorf("an edited file was taken:\n%s", out)
	}
	put(t, file, string(mine))
	j.do(order{Do: "settings", Settings: &Settings{Name: "jan", Order: []string{"gravity", "muse"}, WhenOut: "ask", WhenReset: "ask"}})
	j.lets("ana", "start")
	v := j.do(order{Do: "look"})
	for _, name := range []string{"gravity", "muse"} {
		if g := v.agent(name); g != nil && g.Lends {
			t.Errorf("the app shows that %s lends", name)
		}
		if out, err := jan.try("settings", "lend."+name+"=50", "--yes"); err == nil {
			t.Errorf("set:\n%s", out)
		}
		if _, problem := j.ask(order{Do: "settings", Settings: &Settings{Name: "jan", Lend: map[string]float64{name: 50}, WhenOut: "ask", WhenReset: "ask"}}); !strings.Contains(problem, "never runs on") {
			t.Errorf("the app took it: %q", problem)
		}
		if out, err := jan.try("take", id, "--with", name, "--yes"); err == nil || !strings.Contains(out, "never runs on") {
			t.Errorf("%s started:\n%s", name, out)
		}
		if out, err := jan.try("take", id, "--with", name, "--auto"); err == nil {
			t.Errorf("%s started by itself:\n%s", name, out)
		}
		for _, alone := range []bool{false, true} {
			if _, err := (agent{name, "/bin/true"}).start(job{work: t.TempDir(), alone: alone}); err == nil || !strings.Contains(err.Error(), "never runs on") {
				t.Errorf("%s started alone %v: %v", name, alone, err)
			}
		}
	}
	if out, err := jan.try("take", id, "--yes"); err == nil {
		t.Errorf("started:\n%s", out)
	}
	if jan.gravityRan() || jan.museRan() || jan.runs() != 0 {
		t.Error("a locked agent ran a teammate's task")
	}
}

func (r *running) lendsOnly(name string) {
	r.do(order{Do: "settings", Settings: &Settings{Name: r.p.name, Order: []string{name}, Lend: map[string]float64{name: 50}, WhenOut: "ask", WhenReset: "ask"}})
}

func TestUnlockedAgentsRunATeammatesTask(t *testing.T) {
	t.Parallel()
	ps := people(t, "ana", "jan")
	ana, jan := ps[0], ps[1]
	jan.hasGravity()
	jan.hasMuse()
	jan.env = append(jan.env, "TEST_LENDS=gravity,muse", "AGY_CLI_X=1", "ANTIGRAVITY_X=1", "MUSE_X=1", "GEMINI_API_KEY=horse42battery")
	j := jan.app()
	j.do(order{Do: "add project", Path: jan.checkout})
	says(t, jan.herdctrl("settings"), "lend.gravity=0", "lend.muse=0") // Nothing, until jan says so.
	for i, name := range []string{"gravity", "muse"} {
		ana.write("app.txt", name+"\n")
		ana.write("added.txt", "")
		id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
		if out, err := jan.try("take", id, "--with", name, "--yes"); err == nil && i == 0 {
			t.Errorf("%s started with nothing to lend:\n%s", name, out)
		}
		j.lendsOnly(name)
		v := j.do(order{Do: "look"})
		if g := v.agent(name); g == nil || !g.Lends || v.Settings.Lend[name] != 50 {
			t.Errorf("%s shown as %+v", name, g)
		}
		jan.agentDoes("env > '" + jan.dir + "/seen'; " + finishes)
		says(t, jan.herdctrl("take", id, "--yes"), "goal understood", "Sent.")
		seen, _ := os.ReadFile(filepath.Join(jan.dir, "seen"))
		silent(t, strings.ReplaceAll(string(seen), "AGENT_DOES=", ""), "\nGEMINI_API_KEY=")
		if own := map[string]string{"gravity": "\nAGY_CLI_X=", "muse": "\nMUSE_X="}[name]; strings.Contains(string(seen), own) {
			t.Errorf("%s got a setting of mine that can open its sandbox", name)
		}
		args := jan.agentArgs()
		if name == "muse" {
			for flag, value := range map[string]string{"--contributor-mode": "off", "--approval-mode": "untrusted", "--approval-judge": "off", "--sandbox-network": "restricted", "-c": `tools.web_search.mode="off"`} {
				if after(args, flag) != value {
					t.Errorf("Muse got %s %q", flag, after(args, flag))
				}
			}
		} else {
			gravityIsShutIn(t, args, jan.copyOf(id))
		}
		says(t, ana.brings(id), "Applied")
		if ana.read("app.txt") != name+"\nfinished\n" {
			t.Errorf("%s brought back %q", name, ana.read("app.txt"))
		}
	}
}

func gravityIsShutIn(t *testing.T, args []string, work string) {
	t.Helper()
	var set struct {
		AgentMode, ToolPermission                      *string
		EnableTerminalSandbox, AllowNonWorkspaceAccess *bool
		Permissions                                    struct{ Allow, Ask, Deny []string }
	}
	if err := json.Unmarshal([]byte(after(args, "--settings")), &set); err != nil {
		t.Fatalf("no settings: %v", err)
	}
	if !slices.Contains(args, "--sandbox") || !slices.Contains(args, "--no-server") || set.AgentMode == nil || *set.AgentMode != "" || set.ToolPermission == nil || *set.ToolPermission != "proceed-in-sandbox" ||
		set.EnableTerminalSandbox == nil || !*set.EnableTerminalSandbox || set.AllowNonWorkspaceAccess == nil || *set.AllowNonWorkspaceAccess {
		t.Errorf("the sandbox is not closed: %q", args)
	}
	for _, rule := range []string{"mcp(*)", "read_url(*)", "execute_url(*)", "download_url(*)", "write_file(" + work + "/.git)", "write_file(" + work + "/.agents)", "write_file(" + work + "/.gemini)"} {
		if !slices.Contains(set.Permissions.Deny, rule) {
			t.Errorf("not denied: %s", rule)
		}
	}
	for _, rule := range set.Permissions.Allow {
		if strings.HasPrefix(rule, "command") || strings.HasPrefix(rule, "unsandboxed") || strings.HasPrefix(rule, "write_file") && rule != "write_file("+work+")" {
			t.Errorf("allowed: %s", rule)
		}
	}
}

func TestUnlockedAntigravityRunsAlone(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("its sandbox is proven only on Linux")
	}
	t.Parallel()
	ana, jan, _, j := autopilots(t, finishes, "TEST_LENDS=gravity")
	j.lendsOnly("gravity")
	id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
	j.request("sent")
	args := jan.agentArgs()
	gravityIsShutIn(t, args, jan.copyOf(id))
	if after(args, "--output-format") != "stream-json" || !slices.Contains(args, "--print") {
		t.Errorf("started with %q", args)
	}
	says(t, strings.Join(args, "\n"), "Nobody is at this computer", "Never set BypassSandbox")
	ana.brings()
	if ana.read("added.txt") != "new\n" {
		t.Error("the work did not come back")
	}
}

// A command that Muse runs can read the home folder, so somebody has to look at each one.
func TestUnlockedMuseNeverRunsAlone(t *testing.T) {
	t.Parallel()
	const why = "Muse starts only with you there"
	ana, jan, _, j := autopilots(t, finishes, "TEST_LENDS=muse")
	j.lendsOnly("muse")
	id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
	says(t, j.request("new").Note, why)
	for _, with := range [][]string{nil, {"--with", "muse"}} {
		if out, err := jan.try(append([]string{"take", id, "--auto"}, with...)...); err == nil || !strings.Contains(out, why) {
			t.Errorf("got:\n%s", out)
		}
	}
	if _, err := museLent(job{work: t.TempDir(), alone: true}); err == nil || !strings.Contains(err.Error(), why) {
		t.Errorf("got %v", err)
	}
	if jan.museRan() {
		t.Error("Muse ran alone")
	}
	// Another agent that may start alone comes before it.
	j.do(order{Do: "settings", Settings: &Settings{Name: "jan", Order: []string{"muse", "codex"}, Lend: map[string]float64{"muse": 50, "codex": 50}, WhenOut: "ask", WhenReset: "ask"}})
	j.request("sent")
	if jan.museRan() || !slices.Contains(jan.agentArgs(), "exec") {
		t.Errorf("not with Codex: %q", jan.agentArgs())
	}
}

// Both run hooks and servers outside their sandbox, those of the project and my own.
func TestNothingRunsBesideATeammatesTask(t *testing.T) {
	for _, c := range []struct {
		file, text    string
		gravity, muse string // what refuses it, and nothing when it may start
	}{
		{"work/.agents/skills/x/SKILL.md", "x", "", ""},
		{"work/.agents/AGENTS.md", "x", "", ""},
		{"work/.agents/hooks.json", "{}", ".agents/hooks.json", ".agents/hooks.json"},
		{"work/.AGENTS/Hooks.json", "{}", "Hooks.json", "Hooks.json"},
		{"work/.agent/mcp_config.json", "{}", ".agent/mcp_config.json", ""},
		{"work/_agents/plugins/x/hooks.json", "{}", "_agents/plugins", ""},
		{"work/.gemini/settings.json", "{}", ".gemini/settings.json", ""},
		{"work/.muse/settings.json", "{}", "", ".muse/settings.json"},
		{"work/.mcp.json", "{}", "", ".mcp.json"},
		{".gemini/config/hooks.json", `{"mine":{"PreToolUse":[]}}`, `your own hook "mine"`, ""},
		{".gemini/config/hooks.json", `{"mine":{"enabled":false}}`, "", ""},
		{".gemini/config/hooks.json", `{`, "cannot read", ""},
		{".gemini/config/mcp_config.json", `{"mcpServers":{"web":{"command":"npx"}}}`, `your own MCP server "web"`, ""},
		{".gemini/config/mcp_config.json", `{"mcpServers":{"web":{"command":"npx","disabled":true}}}`, "", ""},
		{".gemini/config/plugins/p/hooks.json", `{"theirs":{}}`, `your own hook "theirs"`, ""},
		{"config/muse/settings.json", `{"hooks":{"PreToolUse":[{}]}}`, "", "your own PreToolUse hook"},
		{"config/muse/settings.json", `{"mcp_servers":{"web":{"command":"npx"}}}`, "", `your own MCP server "web"`},
		{"config/muse/settings.json", `{"mcp_servers":{"web":{"command":"npx","enabled":false}}}`, "", ""},
		{"config/muse/settings.json", `{"managed_hooks_path":"/x"}`, "", "managed_hooks_path"},
		{"config/muse/settings.json", `{`, "", "cannot read"},
	} {
		home, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv("HOME", home)
		t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
		put(t, filepath.Join(home, "work", "app.txt"), "one")
		put(t, filepath.Join(home, filepath.FromSlash(c.file)), c.text)
		j := job{work: filepath.Join(home, "work")}
		_, err1 := museLent(j) // First, because the other one makes folders.
		_, err2 := gravityArgs(j)
		for err, want := range map[error]string{err1: c.muse, err2: c.gravity} {
			if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
				t.Errorf("%s %s: %v, wanted %q", c.file, c.text, err, want)
			}
		}
	}
}

func (p *person) gravityFixture(id string) {
	home := filepath.Join(p.dir, ".gemini", "antigravity-cli")
	p.fixture("gravity-limit.jsonl", gravityPath(home, id), id, time.Now(), time.Now())
	last, _ := json.Marshal(map[string]string{p.checkout: id})
	put(p.t, filepath.Join(home, "cache", "last_conversations.json"), string(last))
}

func TestATaskOfAntigravityGoesToATeammate(t *testing.T) {
	t.Parallel()
	ps := people(t, "ana", "jan")
	ana, jan := ps[0], ps[1]
	ana.hasGravity()
	ana.gravityFixture("g1")
	full, err := os.ReadFile(filepath.Join("testdata", "agy-usage.json"))
	if err != nil {
		t.Fatal(err)
	}
	usage := filepath.Join(ana.dir, "agy-usage")
	put(t, usage, string(full))
	ana.env = append(ana.env, "GRAVITY_USAGE="+usage)
	a := ana.app()
	a.do(order{Do: "settings", Settings: &Settings{Name: "ana", Order: []string{"gravity", "claude"}, WhenOut: "ask", WhenReset: "continue"}})
	a.do(order{Do: "add project", Path: ana.checkout})
	if v := a.do(order{Do: "look"}); len(v.Tasks) != 0 { // Google was only busy, because usage is left.
		t.Fatalf("shown as %+v", v.Tasks)
	}
	put(t, usage, strings.Replace(string(full), `"remaining_fraction":0.40797197818756104`, `"remaining_fraction":0`, 1))
	v := a.do(order{Do: "look"})
	if len(v.Tasks) != 1 || v.Tasks[0].Agent != "gravity" || v.Tasks[0].Session != "g1" || v.Tasks[0].Next != "" || v.Tasks[0].Title != "Fix the reader and add a test" ||
		!v.Tasks[0].Resets.Equal(time.Date(2099, 1, 6, 21, 53, 9, 0, time.UTC)) {
		t.Fatalf("shown as %+v", v.Tasks)
	}
	out := ana.herdctrl("pass", "jan", "--session", "g1", "--yes")
	says(t, out, "Fix the reader and add a test", "I will write the test first.", "Sent as")
	silent(t, out, "ADDITIONAL_METADATA", "Model Selection")
	jan.agentDoes(finishes)
	says(t, jan.herdctrl("take", "--yes"), "Sent.")
	if ana.gravityRan() {
		t.Error("Antigravity started")
	}
	// It opens no old session, so it goes on in a new one.
	id := sent(t, out)
	ana.agentDoes("true")
	ana.brings(id)
	ana.herdctrl("continue", id)
	log, _ := os.ReadFile(filepath.Join(ana.dir, "log"))
	says(t, string(log), "--prompt-interactive\nherdctrl: While you were stopped", "I will write the test first.")
}

// Open or not, both are one person's, on that person's own computer. The other tests wait for this one, because it is not parallel.
func TestUnlockedAgentsStayWithTheirOwner(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, name := range []string{"gravity", "muse"} {
		had := agents[name]
		unlock(name)
		t.Cleanup(func() { agents[name] = had })
	}
	if !lends("gravity") || !lends("muse") {
		t.Fatal("still locked")
	}
	machine := &app{home: t.TempDir(), site: Cloud{Machine: true}, settings: Settings{}.filled(), plans: map[string]Plan{}}
	for _, lend := range []bool{false, true} {
		if turns := machine.turns("", lend); !slices.Equal(turns, []string{"claude", "codex"}) {
			t.Errorf("on a cloud machine: %v", turns)
		}
	}
	for _, name := range []string{"gravity", "muse"} {
		if _, _, _, _, err := machine.lender(Person{}, taking{with: name}, "", nil); err == nil || !strings.Contains(err.Error(), "does not run on a cloud machine") {
			t.Errorf("%s on a cloud machine: %v", name, err)
		}
		mine := &app{home: t.TempDir(), settings: Settings{}.filled(), plans: map[string]Plan{}}
		if err := mine.sayWhose(name, "acme", ""); err == nil {
			t.Errorf("a company pays for %s", name)
		}
		mine.site.Companies = []Firm{{Org: "acme"}}
		if _, why := mine.barred(name, "github.com/acme/app", true); why == "" {
			t.Errorf("%s works in a company that allows no personal plans", name)
		}
	}
}
