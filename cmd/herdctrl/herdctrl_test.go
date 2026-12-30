package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
)

// The test binary doubles as herdctrl, so every test goes through the real commands.
func TestMain(m *testing.M) {
	if os.Getenv("GH_CALLED") != "" {
		gh(os.Args)
		os.Exit(0)
	}
	if os.Getenv("HERDCTRL_AS_COMMAND") != "" {
		unlock(os.Getenv("TEST_LENDS"))
		lentNames = regexp.MustCompile(lentNames.String() + "|^AGENT_") // for the stand-in
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

var (
	plantedKey = "sk-" + strings.Repeat("a1B2", 8)
	sentAs     = regexp.MustCompile(`Sent as ([0-9a-f]{16})`)
)

// The stand-in answers the two usage questions like the real tools do, from a file that a test can change,
// one for each agent or one for both. A second plan has both in its own folder, where signing in puts them.
const standIn = `#!/bin/sh
case ${0##*/} in claude) home=$CLAUDE_CONFIG_DIR plan=pro ;; *) home=$CODEX_HOME plan=plus ;; esac
p=$(cat "$home/used" 2>/dev/null || cat "$AGENT_USAGE.${0##*/}" 2>/dev/null || cat "$AGENT_USAGE" 2>/dev/null || echo 10)
plan=$(cat "$home/plan" 2>/dev/null || echo $plan)
org=$(cat "$home/org" 2>/dev/null)
case "$*" in
--version) echo "${AGENT_VERSION:-99.0.0}"; exit ;;
"auth status") echo '{"loggedIn":true,"subscriptionType":"'$plan'","orgId":"'"$plan$org"'","orgName":"'"$org"'"}'; exit ;;
"login status") exit ;;
"auth login"|login) [ -n "$SIGNS_IN" ] || exit 1; mkdir -p "$home"; echo "$SIGNS_IN" > "$home/plan"; printf '%s' "$SIGNS_IN_AT" > "$home/org"; exit ;;
"auth logout"|logout) rm -f "$home/plan" "$home/org"; exit ;;
*/usage*) while [ -f "$home/slow" ]; do sleep 0.1; done; [ -f "$home/objects" ] && cat "$home/objects" && exit 1; echo '{"usage_report":{"rate_limits":{"limits":[{"group":"weekly","percent":99,"resets_at":"2099-01-01T00:00:00Z","scope":{"model":{}}},{"group":"weekly","percent":'$p',"resets_at":"2099-01-01T00:00:00Z","scope":null}]}}}'; exit ;;
app-server) echo '{"id":0,"result":{}}'; echo '{"id":1,"result":{"rateLimits":{"planType":"'$plan'","primary":{"usedPercent":'$p',"windowDurationMins":10080,"resetsAt":4070908800}}}}'; cat > /dev/null; exit ;;
esac
printf '%s\n' "$@" > "$AGENT_LOG"
pwd -P >> "$AGENT_LOG"
eval "$AGENT_DOES"
`

const finishes = `echo 'goal understood' > .herdctrl/summary.md
echo 'tests pass' > .herdctrl/return.md
echo finished >> app.txt
echo new > added.txt`

type person struct {
	t                   *testing.T
	name, dir, checkout string
	env                 []string
	wire                *wire // when tasks go through the line
}

func (p *person) exec(env []string, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir, cmd.Env = p.checkout, append(append(os.Environ(), p.env...), env...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// feeds runs git with something on its standard input.
func (p *person) feeds(in string, args ...string) string {
	p.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir, cmd.Env, cmd.Stdin = p.checkout, append(os.Environ(), p.env...), strings.NewReader(in)
	out, err := cmd.Output()
	if err != nil {
		p.t.Fatalf("git %v: %v", args, err)
	}
	return strings.TrimSpace(string(out))
}

// branches lists the herdctrl branches of one kind on the remote, such as "join-".
func (p *person) branches(kind string) (names []string) {
	p.t.Helper()
	for line := range strings.Lines(p.git("ls-remote", "origin", boxRefs+kind+"*")) {
		_, name, _ := strings.Cut(strings.TrimSpace(line), "refs/")
		names = append(names, name)
	}
	return names
}

func (p *person) git(args ...string) string {
	p.t.Helper()
	out, err := p.exec(nil, "git", args...)
	if err != nil {
		p.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(out)
}

func (p *person) try(args ...string) (string, error) {
	return p.exec([]string{"HERDCTRL_AS_COMMAND=1"}, os.Args[0], args...)
}

func (p *person) herdctrl(args ...string) string {
	p.t.Helper()
	out, err := p.try(args...)
	if err != nil {
		p.t.Fatalf("%s: herdctrl %v: %v\n%s", p.name, args, err, out)
	}
	return out
}

// brings looks at a result and says yes to it.
func (p *person) brings(id ...string) string {
	p.t.Helper()
	cmd := exec.Command(os.Args[0], append([]string{"back"}, id...)...)
	cmd.Dir, cmd.Env, cmd.Stdin = p.checkout, append(append(os.Environ(), p.env...), "HERDCTRL_AS_COMMAND=1"), strings.NewReader("y\n")
	out, err := cmd.CombinedOutput()
	if err != nil {
		p.t.Fatalf("%s: herdctrl back %v: %v\n%s", p.name, id, err, out)
	}
	return string(out)
}

// copyOf is the folder where the agent of this person worked on a task.
func (p *person) copyOf(id string) string {
	p.t.Helper()
	found, _ := filepath.Glob(filepath.Join(p.dir, "herdctrl", "work", id+"-*"))
	if len(found) != 1 {
		p.t.Fatalf("copies of %s: %q", id, found)
	}
	return found[0]
}

func (p *person) agentDoes(script string) { p.env = append(p.env, "AGENT_DOES="+script) }

func (p *person) uses(agent, percent string) {
	p.t.Helper()
	if err := os.WriteFile(filepath.Join(p.dir, "usage."+agent), []byte(percent), 0o600); err != nil {
		p.t.Fatal(err)
	}
}

func (p *person) write(name, text string) {
	p.t.Helper()
	path := filepath.Join(p.checkout, name)
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte(text), 0o644)); err != nil {
		p.t.Fatal(err)
	}
}

func (p *person) read(name string) string {
	data, err := os.ReadFile(filepath.Join(p.checkout, name))
	if err != nil {
		return "missing"
	}
	return string(data)
}

func (p *person) session(id string, entries ...map[string]any) {
	p.t.Helper()
	folder := regexp.MustCompile(`[^A-Za-z0-9]`).ReplaceAllString(p.checkout, "-")
	p.jsonl(filepath.Join(p.dir, "claude", "projects", folder, id+".jsonl"), entries...)
}

func (p *person) jsonl(path string, entries ...map[string]any) {
	p.t.Helper()
	var text strings.Builder
	for _, e := range entries {
		line, _ := json.Marshal(e)
		text.Write(append(line, '\n'))
	}
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte(text.String()), 0o644)); err != nil {
		p.t.Fatal(err)
	}
}

// knows connects a person to another one in acme, as an invitation does. The other one does not know it.
func (p *person) knows(o *person) {
	p.t.Helper()
	mine, theirs := p.loaded(), o.loaded()
	both := []string{mine.key, theirs.key}
	slices.Sort(both)
	raw := sha256.Sum256([]byte(strings.Join(both, "")))
	sum := sha256.Sum256(raw[:])
	mine.people = append(mine.people, Person{Name: o.name, Key: theirs.key, Rule: Rule{}.filled(), Places: []string{acme}})
	if err := errors.Join(mine.meet(theirs.key, theirs.me.public, append(raw[:], sum[:]...)), mine.write("people.json", mine.people)); err != nil {
		p.t.Fatal(err)
	}
}

// loaded is what herdctrl works with on this person's computer.
func (p *person) loaded() *app {
	p.t.Helper()
	a, err := loadFrom(filepath.Join(p.dir, "herdctrl"), true)
	if err != nil {
		p.t.Fatal(err)
	}
	return a
}

func (p *person) key() string {
	fields := strings.Fields(p.herdctrl("me", p.name))
	return fields[len(fields)-1]
}

func says(t *testing.T, text string, wanted ...string) {
	t.Helper()
	for _, w := range wanted {
		if !strings.Contains(text, w) {
			t.Errorf("missing %q in:\n%s", w, text)
		}
	}
}

func silent(t *testing.T, text string, unwanted ...string) {
	t.Helper()
	for _, w := range unwanted {
		if strings.Contains(text, w) {
			t.Errorf("unexpected %q in:\n%s", w, text)
		}
	}
}

func human(text string) map[string]any {
	return map[string]any{"type": "user", "turnOrigin": "human", "promptSource": "typed",
		"message": map[string]any{"content": text}}
}

func agentSays(text string) map[string]any {
	return map[string]any{"type": "assistant", "message": map[string]any{"content": []any{
		map[string]any{"type": "text", "text": text}}}}
}

// The bare remote stands in for this project on a git host, so that it has an identity.
const (
	hosted = "https://github.com/acme/app.git"
	acme   = "github.com/acme"
)

// people makes checkouts of one bare remote. The first person has an unfinished task: an unpushed commit, a
// staged edit, an unstaged edit and an untracked file. The first two are connected to each other in acme.
func people(t *testing.T, names ...string) []*person {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	remote, bin := filepath.Join(root, "remote.git"), filepath.Join(root, "bin")
	if err := errors.Join(os.Mkdir(bin, 0o755), os.WriteFile(filepath.Join(bin, "claude"), []byte(standIn), 0o755),
		os.WriteFile(filepath.Join(bin, "codex"), []byte(standIn), 0o755),
		// The app also looks in ~/.local/bin, where a real agy or muse may be. These are not signed in.
		os.WriteFile(filepath.Join(bin, "muse"), []byte("#!/bin/sh\necho 'muse usage: not logged in: run `muse login` first' >&2\nexit 1\n"), 0o755),
		os.WriteFile(filepath.Join(bin, "agy"), []byte("#!/bin/sh\nexit 1\n"), 0o755),
		// No test may reach the real GitHub.
		os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\nGH_CALLED=1 exec '"+os.Args[0]+"' \"$@\"\n"), 0o755)); err != nil {
		t.Fatal(err)
	}
	var out []*person
	clone := func(p *person) {
		p.git("clone", "-q", remote, filepath.Join(p.dir, "app"))
		p.checkout = filepath.Join(p.dir, "app")
		p.git("remote", "set-url", "origin", hosted)
		p.git("config", "url."+remote+".insteadOf", hosted)
	}
	for _, name := range names {
		dir := filepath.Join(root, name)
		p := &person{t: t, name: name, dir: dir, checkout: root, env: []string{
			"PATH=" + bin + ":/usr/bin:/bin", "HERDCTRL_HOME=" + filepath.Join(dir, "herdctrl"), "AGENT_LOG=" + filepath.Join(dir, "log"),
			"AGENT_USAGE=" + filepath.Join(dir, "usage"), "HERDCTRL_TERMINAL=sh", "HERDCTRL_BROWSER=none",
			"CLAUDE_CONFIG_DIR=" + filepath.Join(dir, "claude"), "CODEX_HOME=" + filepath.Join(dir, "codex"),
			"XDG_DATA_HOME=" + filepath.Join(dir, "data"), "XDG_CONFIG_HOME=" + filepath.Join(dir, "config"),
			"GIT_CONFIG_GLOBAL=/dev/null", "GIT_AUTHOR_NAME=x", "GIT_AUTHOR_EMAIL=x@x", "GIT_COMMITTER_NAME=x", "GIT_COMMITTER_EMAIL=x@x"}}
		if len(out) == 0 {
			p.git("init", "-q", "--bare", "-b", "main", remote)
			clone(p)
			p.write("app.txt", "one\n")
			p.write("other.txt", "other\n")
			p.write(".gitignore", "ignored.txt\n")
			p.git("add", "-A")
			p.git("commit", "-qm", "start")
			p.git("push", "-q", "origin", "HEAD:main")
		} else {
			clone(p)
		}
		out = append(out, p)
	}
	a, b := out[0], out[1]
	a.write("committed.txt", "unpushed\n")
	a.git("add", "-A")
	a.git("commit", "-qm", "unpushed work")
	a.write("app.txt", "one\nstaged\n")
	a.git("add", "app.txt")
	a.write("app.txt", "one\nstaged\nunstaged\n")
	a.write("untracked.txt", "untracked\n")
	a.write("ignored.txt", "private\n")
	a.session("s1", human("Build the login page"), agentSays("The form is done, the check is next"))
	for _, p := range out[:2] {
		if err := p.loaded().setName(p.name); err != nil {
			t.Fatal(err)
		}
	}
	a.knows(b)
	b.knows(a)
	if overLine(t) {
		refuses := "#!/bin/sh\ncase $1 in refs/herdctrl/*-*) ;; refs/herdctrl/*) exit 1 ;; esac\n"
		if err := os.WriteFile(filepath.Join(remote, "hooks", "update"), []byte(refuses), 0o755); err != nil {
			t.Fatal(err)
		}
		newWire(t).joins(out...)
	}
	return out
}

func sent(t *testing.T, out string) string {
	t.Helper()
	m := sentAs.FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("not sent:\n%s", out)
	}
	return m[1]
}

func (p *person) state() string {
	index, _ := os.ReadFile(filepath.Join(p.checkout, ".git", "index"))
	return p.git("for-each-ref") + p.git("rev-parse", "HEAD") + p.git("stash", "list") + string(index) +
		p.git("status", "--porcelain=v2", "--branch") + p.read("app.txt") + p.git("count-objects")
}

func TestRoundTrip(t *testing.T) {
	both(t, func(t *testing.T) {
		ps := people(t, "ana", "jan")
		ana, jan := ps[0], ps[1]

		before := ana.state()
		out := ana.herdctrl("pass", "jan", "--note", "use the old form", "--yes")
		if after := ana.state(); after != before {
			t.Errorf("pass changed the sender's checkout:\n%s\n---\n%s", before, after)
		}
		says(t, out, "Build the login page", "The form is done", "use the old form", "untracked.txt", "committed.txt")
		silent(t, out, "ignored.txt")
		id := sent(t, out)
		says(t, ana.herdctrl("pass", "jan", "--note", "use the old form", "--yes"), "Already sent")

		jan.agentDoes(`cat app.txt committed.txt untracked.txt > .herdctrl/saw; ls >> .herdctrl/saw; git remote >> .herdctrl/saw; ` + finishes)
		says(t, jan.herdctrl("take", "--yes"), "From ana", "goal understood", "tests pass", "herdctrl back "+id)
		work := jan.copyOf(id)
		saw, _ := os.ReadFile(filepath.Join(work, ".herdctrl", "saw"))
		if string(saw) != "one\nstaged\nunstaged\nunpushed\nuntracked\napp.txt\ncommitted.txt\nother.txt\nuntracked.txt\n" {
			t.Errorf("the agent saw:\n%s", saw)
		}
		log, _ := os.ReadFile(filepath.Join(jan.dir, "log"))
		says(t, string(log), "--restricted", "manual", "--strict-mcp-config", ".herdctrl/task.md", work)
		if status := jan.git("status", "--porcelain"); status != "" {
			t.Errorf("take changed the taker's checkout: %s", status)
		}
		says(t, jan.herdctrl("take", "--yes"), "Nothing to take")

		out = ana.brings()
		says(t, out, "goal understood", "tests pass", "1\t0\tadded.txt", "Applied")
		if ana.read("app.txt") != "one\nstaged\nunstaged\nfinished\n" || ana.read("added.txt") != "new\n" || ana.read(".herdctrl/return.md") != "missing" {
			t.Errorf("wrong files after back: %q %q", ana.read("app.txt"), ana.read("added.txt"))
		}
		ana.write("app.txt", "my later edit\n")
		says(t, ana.brings(id), "already applied")
		says(t, ana.brings(), "Nothing to bring back")
		if ana.read("app.txt") != "my later edit\n" {
			t.Error("a second back changed files")
		}
	})
}

func TestTakeAgainContinuesTheSameCopy(t *testing.T) {
	both(t, func(t *testing.T) {
		ps := people(t, "ana", "jan")
		ana, jan := ps[0], ps[1]
		id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
		jan.agentDoes("echo half > half.txt; exit 3")
		says(t, jan.herdctrl("take", "--yes"), "nothing was sent", "herdctrl take "+id)
		jan.agentDoes("cat half.txt > more.txt; echo done > .herdctrl/return.md")
		says(t, jan.herdctrl("take", "--yes"), "Sent.")
		jan.agentDoes("true")
		says(t, jan.herdctrl("take", id, "--yes"), "already sent")
		jan.agentDoes("echo later > later.txt")
		says(t, jan.herdctrl("take", id, "--yes"), "Sent.")
		ana.brings()
		if ana.read("more.txt") != "half\n" || ana.read("later.txt") != "later\n" {
			t.Error("the work of an interrupted take was lost")
		}
	})
}

func TestSecretsStayHome(t *testing.T) {
	t.Parallel()
	ps := people(t, "ana", "jan")
	ana, jan := ps[0], ps[1]
	ana.write("config/.env.local", "A=b\n")
	ana.write("settings.txt", "token "+plantedKey+"\n")
	ana.write("blob.bin", "\x00\x01\x02")
	ana.write("large.txt", strings.Repeat("x", tooLarge+1))
	ana.session("s1", human("Use "+plantedKey+" to log in"), map[string]any{"type": "assistant",
		"message": map[string]any{"content": []any{map[string]any{"type": "tool_use", "name": "Bash",
			"input": map[string]any{"command": "cat <<E\n" + plantedKey + "\nE"}}}}})
	objects := ana.git("count-objects")
	out := ana.herdctrl("pass", "jan", "--note", "key "+plantedKey, "--yes")
	silent(t, out, plantedKey)
	says(t, out, "Use [redacted] to log in", "config/.env.local: its name", "settings.txt: holds", "blob.bin: unknown", "large.txt: larger")
	if ana.git("count-objects") != objects {
		t.Error("pass left objects in the sender's repository")
	}

	plant := filepath.Join(jan.dir, "plant") // The environment of the agent would lose it.
	if err := os.WriteFile(plant, []byte("done "+plantedKey), 0o600); err != nil {
		t.Fatal(err)
	}
	jan.agentDoes("ls -A . > .herdctrl/summary.md; cat '" + plant + "' > .herdctrl/return.md; echo A=b > .env")
	out = jan.herdctrl("take", "--yes")
	silent(t, out, plantedKey, "settings.txt\n", "blob.bin\n", "large.txt\n")
	says(t, out, "done [redacted]", ".env: its name")
	says(t, ana.brings(), ".env: its name")
	if ana.read(".env") != "missing" {
		t.Error("the taker's .env came back")
	}
}

func TestIncludeSendsAFileHeldBackByMistake(t *testing.T) {
	both(t, func(t *testing.T) {
		ps := people(t, "ana", "jan")
		ana, jan := ps[0], ps[1]
		ana.session("s1", human("Finish the login"))
		ana.write("login.py", "password = \"placeholder-text\"\n")
		ana.write("other.py", "password = \"placeholder-text\"\n")
		if out, err := ana.try("pass", "jan", "--include", "lgoin.py"); err == nil {
			t.Errorf("a path that matches no changed file was accepted:\n%s", out)
		}
		ana.herdctrl("pass", "jan", "--include", "login.py", "--yes")
		jan.agentDoes(`cp login.py seen.py; test ! -e other.py && echo yes > left-out.txt; echo done > .herdctrl/return.md`)
		says(t, jan.herdctrl("take", "--include", "seen.py", "--yes"), "other.py: holds something")
		ana.brings()
		if got := ana.read("seen.py"); got != "password = \"placeholder-text\"\n" {
			t.Errorf("seen.py holds %q", got)
		}
		if got := ana.read("left-out.txt"); got != "yes\n" {
			t.Errorf("other.py was sent without being included")
		}
	})
}

func TestOnlyTheRightPeopleCanUseABox(t *testing.T) {
	t.Parallel()
	ps := people(t, "ana", "jan", "eve")
	ana, jan, eve := ps[0], ps[1], ps[2]
	eve.knows(ana)
	eve.knows(jan)
	id := sent(t, ana.herdctrl("pass", "jan", "--yes"))

	says(t, eve.herdctrl("take", "--yes"), "Nothing to take")
	if out, err := eve.try("take", id, "--yes"); err == nil {
		t.Errorf("a third person took the task:\n%s", out)
	}
	ana.git("fetch", "-q", "origin", "refs/herdctrl/"+id)
	if names := ana.git("ls-tree", "--name-only", "FETCH_HEAD"); names != "task" {
		t.Errorf("files on the branch: %s", names)
	}
	open := ana.git("log", "--format=%an%ae%s%b", "FETCH_HEAD") + ana.git("cat-file", "blob", "FETCH_HEAD:task")
	silent(t, open, "login", "app.txt", "unstaged", "jan", "ana", "Title")

	// Eve sends Jan a task of her own. Jan is not connected to her, and then knows her only as herself.
	eve.session("e1", human("Do my work"))
	theirs := sent(t, eve.herdctrl("pass", "jan", "--yes"))
	silent(t, jan.herdctrl("take"), "Do my work", theirs)
	jan.knows(eve)
	says(t, jan.herdctrl("take", theirs), "From eve")

	// Eve puts her own sealed result in Ana's box, and replays Ana's task under another name.
	ana.knows(eve)
	eve.git("fetch", "-q", "origin", "refs/herdctrl/"+id, "refs/herdctrl/"+theirs)
	task, forged := eve.git("rev-parse", eve.onRemote(id)+":task"), eve.git("rev-parse", eve.onRemote(theirs)+":task")
	tree := func(entries string) string {
		cmd := exec.Command("sh", "-c", "printf '"+entries+"' | git mktree")
		cmd.Dir = eve.checkout
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	both := eve.git("commit-tree", "-m", "x", "-p", eve.onRemote(id), tree(`100644 blob `+forged+`\tresult\n100644 blob `+task+`\ttask\n`))
	copied := eve.git("commit-tree", "-m", "x", tree(`100644 blob `+task+`\ttask\n`))
	eve.git("push", "-q", "origin", both+":refs/herdctrl/"+id, copied+":refs/herdctrl/0123456789abcdef")
	says(t, ana.brings(), "did not seal", "Nothing to bring back")
	if out, err := jan.try("take", "0123456789abcdef"); err == nil {
		t.Errorf("a copied task was accepted:\n%s", out)
	}
	jan.agentDoes(finishes)
	says(t, jan.herdctrl("take", id, "--yes"), "Sent.")
	says(t, ana.brings(), "Applied")
}

func TestBackNeverOverwritesLaterEdits(t *testing.T) {
	t.Parallel()
	for name, edit := range map[string]func(*person){
		"edited":             func(p *person) { p.write("app.txt", "mine\n") },
		"deleted":            func(p *person) { os.Remove(filepath.Join(p.checkout, "app.txt")) },
		"ignored in the way": func(p *person) { p.write(".git/info/exclude", "added.txt\n"); p.write("added.txt", "mine\n") },
	} {
		t.Run(name, func(t *testing.T) {
			ps := people(t, "ana", "jan")
			ana, jan := ps[0], ps[1]
			id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
			jan.agentDoes(finishes)
			jan.herdctrl("take", "--yes")
			edit(ana)
			app, added, status := ana.read("app.txt"), ana.read("added.txt"), ana.git("status", "--porcelain")
			for range 2 {
				says(t, ana.brings(), "Your files were not changed", "herdctrl-result/"+id)
			}
			if ana.read("app.txt") != app || ana.read("added.txt") != added || ana.git("status", "--porcelain") != status {
				t.Error("back changed files")
			}
			if got := ana.git("show", "herdctrl-result/"+id+":app.txt"); got != "one\nstaged\nunstaged\nfinished" {
				t.Errorf("branch holds %q", got)
			}
		})
	}
}

func TestNothingHappensWithoutAYes(t *testing.T) {
	both(t, func(t *testing.T) {
		ps := people(t, "ana", "jan")
		ana, jan := ps[0], ps[1]
		says(t, ana.herdctrl("pass", "jan"), "Nothing was sent")
		if boxes := ana.tasks(); len(boxes) > 0 {
			t.Errorf("it was sent without a yes: %s", boxes)
		}
		ana.herdctrl("pass", "jan", "--yes")
		says(t, jan.herdctrl("take"), "Nothing was started")
		if _, err := os.Stat(filepath.Join(jan.dir, "log")); err == nil {
			t.Error("the agent started without a yes")
		}
	})
}

func TestTheKeyStaysAndIsPrivate(t *testing.T) {
	t.Parallel()
	ana := people(t, "ana", "jan")[0]
	if first := ana.key(); first != ana.key() {
		t.Error("herdctrl me made a second key")
	}
	if info, err := os.Stat(filepath.Join(ana.dir, "herdctrl", "key")); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("key file: %v %v", info, err)
	}
}

func TestCodexSession(t *testing.T) {
	t.Parallel()
	ps := people(t, "ana", "jan")
	ana, jan := ps[0], ps[1]
	os.RemoveAll(filepath.Join(ana.dir, "claude"))
	say := func(role, text string) map[string]any {
		return map[string]any{"type": "response_item", "payload": map[string]any{"type": "message", "role": role,
			"content": []any{map[string]any{"type": "input_text", "text": text}}}}
	}
	day := filepath.Join(ana.dir, "codex", "sessions", "2026", "01", "02")
	ana.jsonl(filepath.Join(day, "rollout-c1.jsonl"),
		map[string]any{"type": "session_meta", "payload": map[string]any{"id": "c1", "cwd": ana.checkout, "source": "cli"}},
		say("user", "<environment_context>machine</environment_context>"), say("user", "Fix the parser"), say("assistant", "Parser half fixed"),
		map[string]any{"type": "response_item", "payload": map[string]any{"type": "function_call", "name": "shell", "arguments": `{"cmd":"go test"}`}})
	ana.jsonl(filepath.Join(day, "rollout-c2.jsonl"),
		map[string]any{"type": "session_meta", "payload": map[string]any{"id": "c2", "cwd": ana.checkout,
			"source": map[string]any{"subagent": map[string]any{}}}}, say("user", "Subagent work"))
	out := ana.herdctrl("pass", "jan", "--yes")
	says(t, out, "Fix the parser", "Parser half fixed", "shell cmd: go test")
	silent(t, out, "environment_context", "Subagent work")
	id := sent(t, out)

	jan.write("../codex/config.toml", "[mcp_servers.mine]\ncommand = \"x\"\n[mcp_servers.mine.env]\nA = \"b\"\n")
	jan.agentDoes(finishes)
	jan.herdctrl("take", "--with", "codex", "--yes")
	log, _ := os.ReadFile(filepath.Join(jan.dir, "log"))
	says(t, string(log), "mcp_servers.mine.enabled=false", "on-request", `default_permissions="herdctrl"`, "network.enabled=false", `trust_level="untrusted"`)
	jan.write("../codex/config.toml", "mcp_servers = { mine = { command = \"x\" } }\n")
	os.Remove(filepath.Join(jan.dir, "log"))
	says(t, jan.herdctrl("take", id, "--with", "codex", "--yes"), "can't tell which MCP servers")
	if _, err := os.Stat(filepath.Join(jan.dir, "log")); err == nil {
		t.Error("codex started although its MCP servers could not be switched off")
	}
}

func TestWhatTheMessageTakesFromAClaudeSession(t *testing.T) {
	t.Parallel()
	ps := people(t, "ana", "jan")
	ana := ps[0]
	queue := func(operation, content, reason string) map[string]any {
		return map[string]any{"type": "queue-operation", "operation": operation, "content": content, "reason": reason}
	}
	host := human("From the host app")
	host["turnOrigin"], host["promptSource"] = nil, "sdk"
	summary := human("Earlier we chose plan B")
	summary["isCompactSummary"] = true
	meta := human("hidden meta")
	meta["isMeta"] = true
	refusal := agentSays("You hit your limit")
	refusal["isApiErrorMessage"] = true
	notice := human("<task-notification>done</task-notification>")
	entries := []map[string]any{human("FIRST " + strings.Repeat("a", 3000)), host, summary, meta, notice,
		queue("enqueue", "Steered midway", ""), queue("remove", "Steered midway", "absorbed_mid_turn"),
		queue("enqueue", "Also add a test", ""), queue("enqueue", "<task-notification>x</task-notification>", ""), refusal,
		{"type": "custom-title", "customTitle": "Login work"}}
	ana.session("s1", entries...)
	out := ana.herdctrl("pass", "jan")
	says(t, out, "# Login work", "From the host app", "Steered midway", "Earlier we chose plan B", "never saw it\n\nAlso add a test")
	silent(t, out, "hidden meta", "task-notification", "You hit your limit")

	for range 100 {
		entries = append(entries, human("MIDDLE "+strings.Repeat("b", 1000)))
	}
	ana.session("s1", append(entries, human("NEWEST request"))...)
	out = ana.herdctrl("pass", "jan")
	says(t, out, "FIRST", "NEWEST request", "later requests left out")
	silent(t, out, "From the host app")
	if len(out) > messageLimit+1000 {
		t.Errorf("message is %d bytes", len(out))
	}
	ana.session("s1", human(strings.Repeat("é", messageLimit)))
	if out = ana.herdctrl("pass", "jan"); len(out) > messageLimit+1000 {
		t.Errorf("message with one long request is %d bytes", len(out))
	}
}

func TestUnusualFilesSurviveBothWays(t *testing.T) {
	both(t, func(t *testing.T) {
		ps := people(t, "ana", "jan")
		ana, jan := ps[0], ps[1]
		ana.write("sub dir/é \"q\".txt", "no newline at end")
		ana.write("crlf.txt", "a\r\nb \r\n")
		ana.write("pic.png", "\x89PNG\r\n\x1a\n\x00\x01")
		ana.write("run.sh", "#!/bin/sh\n")
		if err := errors.Join(os.Chmod(filepath.Join(ana.checkout, "run.sh"), 0o755), os.Symlink("app.txt", filepath.Join(ana.checkout, "link")),
			os.Remove(filepath.Join(ana.checkout, "other.txt"))); err != nil {
			t.Fatal(err)
		}
		ana.herdctrl("pass", "jan", "--yes")
		jan.agentDoes(`test -x run.sh && test -L link && test ! -e other.txt && cp pic.png pic2.png && cp crlf.txt crlf2.txt &&
git add -A && git -c user.name=x -c user.email=x@x commit -qm work && rm link && chmod -x run.sh &&
printf changed > 'sub dir/é "q".txt' && echo ok > .herdctrl/return.md`)
		says(t, jan.herdctrl("take", "--yes"), "Sent.")
		home := ana.checkout
		ana.checkout = filepath.Join(home, "sub dir")
		says(t, ana.brings(), "Applied")
		ana.checkout = home
		if ana.read("pic2.png") != "\x89PNG\r\n\x1a\n\x00\x01" || ana.read("crlf2.txt") != "a\r\nb \r\n" ||
			ana.read("sub dir/é \"q\".txt") != "changed" || ana.read("link") != "missing" {
			t.Error("files were damaged on the way")
		}
		if info, err := os.Stat(filepath.Join(home, "run.sh")); err != nil || info.Mode()&0o111 != 0 {
			t.Error("the mode change was lost")
		}
	})
}

// The app, its watcher and each command change the same files.
func TestChangesAtOnceAreAllKept(t *testing.T) {
	t.Parallel()
	ana := people(t, "ana", "jan")[0]
	var working sync.WaitGroup
	for i := range 12 {
		working.Go(func() {
			if out, err := ana.try("share", "jan", fmt.Sprint("github.com/acme", i)); err != nil {
				t.Errorf("%v\n%s", err, out)
			}
		})
	}
	working.Wait()
	if v := ana.app().do(order{Do: "look"}); len(v.People[0].Places) != 13 {
		t.Errorf("%d of 13 places are left", len(v.People[0].Places))
	}
}
