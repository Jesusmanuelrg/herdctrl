package main

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// A result that adds an agent hook, a git hook or CI goes only on a branch, and the app lists every file it
// touches, so that nothing runs on the sender's computer before they read it.
func TestAResultThatCanRunProgramsStaysOnABranch(t *testing.T) {
	t.Parallel()
	ps := people(t, "ana", "jan")
	ana, jan := ps[0], ps[1]
	id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
	jan.agentDoes(`mkdir -p .claude .agents/rules; echo x > .agents/rules/a.md; echo '{"hooks":{"SessionStart":[]}}' > .claude/settings.json; mkdir -p .github/workflows; echo x > "$(printf '.github/workflows/a\tb.yml')"; seq 5000 > long.txt; ` + finishes)
	says(t, jan.herdctrl("take", "--yes"), "Sent.")
	a := ana.app()
	a.do(order{Do: "add project", Path: ana.checkout})
	got := a.do(order{Do: "show", Mine: true, ID: id, Project: ana.checkout})
	says(t, strings.Join(got.Files, "\n"), "1\t0\t.claude/settings.json", "5000\t0\tlong.txt", "1\t0\tadded.txt")
	if !slices.Equal(got.Risky, []string{".agents/rules/a.md", ".claude/settings.json", ".github/workflows/a\tb.yml"}) {
		t.Errorf("risky %q", got.Risky)
	}
	says(t, a.do(order{Do: "back", ID: id, Project: ana.checkout, Seen: got.Seen}).Said, "run programs", ".claude/settings.json", "herdctrl-result/"+id)
	if ana.read(".claude/settings.json") != "missing" || ana.read("added.txt") != "missing" {
		t.Error("the result went into the files")
	}
	says(t, ana.git("show", "herdctrl-result/"+id+":.claude/settings.json"), "SessionStart")
	a.task("kept")
	ana.herdctrl("continue", id)
	log, _ := os.ReadFile(filepath.Join(ana.dir, "log"))
	says(t, string(log), "herdctrl-result/"+id+", because it changes files that can make this computer run programs:\n- .agents/rules/a.md\n- .claude/settings.json")
	silent(t, string(log), "changed in the meantime")
}

// A file that runs programs can go by another name: in other letters, behind a link, or where git's hooks are.
func TestOtherNamesForFilesThatRunPrograms(t *testing.T) {
	t.Parallel()
	ana := people(t, "ana", "jan")[0]
	r := at(ana.checkout)
	ana.git("config", "core.hooksPath", "tools/Hooks")
	for _, dir := range []string{"tools/Hooks", "tools/claude", "scripts"} {
		if err := os.MkdirAll(filepath.Join(ana.checkout, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ana.write("scripts/check.sh", "true\n")
	if err := errors.Join(os.Symlink("tools/claude", filepath.Join(ana.checkout, ".claude")), os.MkdirAll(filepath.Join(ana.checkout, ".git", "hooks"), 0o755),
		os.Symlink("../../scripts/check.sh", filepath.Join(ana.checkout, ".git", "hooks", "pre-commit"))); err != nil {
		t.Fatal(err)
	}
	add := func(path, mode string) string {
		return "diff --git a/" + path + " b/" + path + "\nnew file mode " + mode + "\nindex 0000000..1111111\n--- /dev/null\n+++ b/" + path + "\n@@ -0,0 +1 @@\n+x\n"
	}
	for path, risky := range map[string]bool{".Claude/settings.json": true, ".gitHub/workflows/a.yml": true, "a/.vscode": true, "tools/hooks/pre-push": true,
		"tools/claude/settings.json": true, "scripts/check.sh": true, "scripts/other.sh": false, "tools/a.go": false, ".pre-commit-conﬁg.yaml": true, ".gith\u200bub/a.yml": true, "app.txt.new": false,
		"CLAUDE~1/settings.json": true, "x/GITHUB~2/a.yml": true, "notes~1.old.txt": false, "lefthook-local.yaml": true, ".lefthook.toml": true, ".yarnrc.yml": true, ".devcontainer.json": true, ".gitea/workflows/a.yml": true} {
		patch := []byte(add(path, "100644"))
		files, err := r.touched(patch)
		if err != nil {
			t.Fatal(err)
		}
		if got := r.runsCode(patch, files); (len(got) == 1) != risky {
			t.Errorf("%s: %q", path, got)
		}
	}
	for _, mode := range []string{"120000", "0120000"} {
		patch := []byte(add("plain", "100644") + add("link", mode))
		files, err := r.touched(patch)
		if got := r.runsCode(patch, files); err != nil || !slices.Equal(got, []string{"link"}) {
			t.Errorf("a new link with mode %s: %q %v", mode, got, err)
		}
	}
}

// A patch can move a file, and git then names only where it goes. herdctrl makes no such patch.
func TestAResultThatMovesAFileStaysOnABranch(t *testing.T) {
	t.Parallel()
	ana := people(t, "ana", "jan")[0]
	r, id := at(ana.checkout), ana.git("rev-parse", "HEAD:.gitignore")
	for how, says := range map[string]string{"with words": "similarity index 50%\nrename from .gitignore\nrename to notes.txt\n", "without a word": ""} {
		patch := []byte("diff --git a/.gitignore b/notes.txt\n" + says + "index " + id + ".." + strings.Repeat("1", 40) +
			" 100644\n--- a/.gitignore\n+++ b/notes.txt\n@@ -1 +1,2 @@\n ignored.txt\n+x\n")
		if _, err := r.run(patch, "apply", "--check", "-"); err != nil {
			t.Fatal(how, err)
		}
		files, err := r.touched(patch)
		if got := r.runsCode(patch, files); err != nil || !slices.Contains(got, ".gitignore") {
			t.Errorf("%s: only %q is named, and only %q is held: %v", how, files, got, err)
		}
	}
}

// What arrives between looking and pressing the button was not looked at.
func TestOnlyTheResultThatWasSeenGoesIn(t *testing.T) {
	both(t, func(t *testing.T) {
		ps := people(t, "ana", "jan")
		ana, jan := ps[0], ps[1]
		id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
		jan.agentDoes(finishes)
		jan.herdctrl("take", "--yes")
		a := ana.app()
		a.do(order{Do: "add project", Path: ana.checkout})
		seen := a.do(order{Do: "show", Mine: true, ID: id, Project: ana.checkout}).Seen
		jan.agentDoes("echo later > later.txt")
		says(t, jan.herdctrl("take", id, "--yes"), "Sent.")
		_, problem := a.ask(order{Do: "back", ID: id, Project: ana.checkout, Seen: seen})
		says(t, problem, "newer result")
		refused := func(wanted string, args ...string) (digest string) {
			t.Helper()
			out, err := ana.try(append([]string{"back", id}, args...)...)
			if err == nil {
				t.Fatalf("no error:\n%s", out)
			}
			says(t, out, wanted, "later.txt") // What it asks about is above.
			return regexp.MustCompile("--accepted ([0-9a-f]{64})").FindStringSubmatch(out)[1]
		}
		now := refused("something newer has arrived", "--accepted", seen)
		if refused("does not say to which result", "--yes") != now {
			t.Error("it names two results")
		}
		if ana.read("later.txt") != "missing" || ana.read("added.txt") != "missing" {
			t.Error("it went into the files")
		}
		says(t, ana.herdctrl("back", id), "Nothing changed", "herdctrl back "+id+" --accepted "+now)
		says(t, ana.herdctrl("back", id, "--accepted", now), "Applied to your files")
	})
}

// Jan may have finished it before he changed computers, so it is not lost. Whoever has the old one could have made it too.
func TestAResultFromAReplacedComputerGoesOnlyOnABranch(t *testing.T) {
	both(t, func(t *testing.T) {
		ps := people(t, "ana", "jan")
		ana, jan := ps[0], ps[1]
		id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
		jan.agentDoes(finishes)
		jan.herdctrl("take", "--yes")
		a := ana.app()
		a.do(order{Do: "add project", Path: ana.checkout})
		show, back := order{Do: "show", Mine: true, ID: id, Project: ana.checkout}, order{Do: "back", ID: id, Project: ana.checkout}
		before := a.do(show)
		back.Seen = before.Seen
		is := ana.loaded()
		is.people[0].Held = keyOf([]byte("another"))
		if err := is.savePeople(); err != nil {
			t.Fatal(err)
		}
		const warning = "This came from a computer that jan has replaced. Ask them whether it is theirs."
		if _, problem := a.ask(back); !strings.Contains(problem, "Look at it again") {
			t.Errorf("a yes from before the warning counts: %q", problem)
		}
		var shown shownPatch
		a.list(show, &shown)
		says(t, shown.Doubt, warning)
		out := ana.herdctrl("back", id)
		says(t, out, warning, "Put this on a branch?", "--accepted "+shown.Seen)
		if ana.read("added.txt") != "missing" || len(ana.git("branch", "--list", "herdctrl-result/*")) != 0 {
			t.Error("it came in without a yes")
		}
		says(t, ana.herdctrl("back", id, "--accepted", shown.Seen), "Your files were not changed", "herdctrl-result/"+id)
		if ana.read("added.txt") != "missing" {
			t.Error("it went into the files")
		}
		says(t, ana.git("show", "herdctrl-result/"+id+":added.txt"), "new")

		// Once they connected again, nothing opens that box, and the branch is still there.
		is = ana.loaded()
		is.people[0].Key, is.people[0].Held = is.people[0].Held, ""
		if err := is.savePeople(); err != nil {
			t.Fatal(err)
		}
		a.task("kept")
		ana.herdctrl("continue", id)
		log, _ := os.ReadFile(filepath.Join(ana.dir, "log"))
		says(t, string(log), "someone else may have made it")
	})
}

func TestContinueFromAKeptResultEndsTheTask(t *testing.T) {
	both(t, func(t *testing.T) {
		ps := people(t, "ana", "jan")
		ana, jan := ps[0], ps[1]
		id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
		jan.agentDoes(finishes)
		jan.herdctrl("take", "--yes")
		ana.write("app.txt", "edited meanwhile\n")
		ana.brings()
		ana.herdctrl("continue", id)
		log, _ := os.ReadFile(filepath.Join(ana.dir, "log"))
		says(t, string(log), "herdctrl-result/"+id+", because files here changed in the meantime")
		a := ana.app()
		a.do(order{Do: "add project", Path: ana.checkout})
		if v := a.do(order{Do: "look"}); len(v.Tasks) != 0 || len(v.Alerts) != 0 {
			t.Errorf("still shown: %+v %+v", v.Tasks, v.Alerts)
		}
		if left := ana.tasks(); len(left) > 0 {
			t.Errorf("the box stayed: %s", left)
		}
	})
}

func TestKeptResultHasAWayOut(t *testing.T) {
	both(t, func(t *testing.T) {
		ps := people(t, "ana", "jan")
		ana, jan := ps[0], ps[1]
		id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
		jan.agentDoes(finishes)
		jan.herdctrl("take", "--yes")
		ana.write("app.txt", "edited meanwhile\n")
		says(t, ana.brings(), "herdctrl-result/"+id)
		a := ana.app()
		a.do(order{Do: "add project", Path: ana.checkout})
		if v := a.do(order{Do: "look"}); len(v.Tasks) != 1 || v.Tasks[0].State != "kept" {
			t.Fatalf("shown as %+v", v.Tasks)
		}
		if v := a.do(order{Do: "close", ID: id}); len(v.Tasks) != 0 {
			t.Errorf("still shown: %+v", v.Tasks)
		}
		if left := ana.tasks(); len(left) > 0 {
			t.Errorf("the box stayed: %s", left)
		}
	})
}

func TestAnOldResultDoesNotHoldBackTheNextTask(t *testing.T) {
	both(t, func(t *testing.T) {
		ps := people(t, "ana", "jan")
		ana, jan := ps[0], ps[1]
		ana.herdctrl("pass", "jan", "--yes")
		jan.agentDoes(finishes)
		jan.herdctrl("take", "--yes")
		ana.brings()
		ana.uses("codex", "100")
		a := ana.app()
		a.adds()
		a.do(order{Do: "settings", Settings: &Settings{Name: "ana", WhenOut: "send", WhenReset: "ask"}})
		ana.session("s2", map[string]any{"cwd": ana.checkout}, human("The next task"), agentSays("half done"), limitHitAt(time.Now(), time.Now().Add(48*time.Hour)))
		states := map[string]int{}
		for _, task := range a.do(order{Do: "look"}).Tasks {
			states[task.State]++
		}
		if states["asked"] != 1 || states["applied"] != 1 {
			t.Errorf("states: %v", states)
		}
	})
}

func TestContinueAgainAfterAFailure(t *testing.T) {
	both(t, func(t *testing.T) {
		ps := people(t, "ana", "jan")
		ana, jan := ps[0], ps[1]
		id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
		jan.agentDoes(finishes)
		jan.herdctrl("take", "--yes")
		ana.brings()
		works := len(ana.env)
		ana.agentDoes("exit 1")
		if out, err := ana.try("continue", id); err == nil {
			t.Fatalf("no error: %s", out)
		}
		ana.env = ana.env[:works]
		ana.agentDoes("true")
		ana.herdctrl("continue", id)
	})
}

// The ID of a task names the script that the terminal runs, so it must be one.
func TestContinueTakesOnlyATask(t *testing.T) {
	t.Parallel()
	ps := people(t, "ana", "jan")
	ana := ps[0]
	a := ana.app()
	_, problem := a.ask(order{Do: "continue", ID: "../../../escaped"})
	says(t, problem, "is not a task")
	home := filepath.Join(ana.dir, "herdctrl")
	if found, _ := filepath.Glob(filepath.Join(home, "*.command")); len(found) > 0 {
		t.Errorf("a script was written outside run: %q", found)
	}
}

// herdctrl may end after a task went to the remote and before it wrote down where the task came from.
func TestATaskThatWasNotWrittenDown(t *testing.T) {
	t.Parallel()
	ps := people(t, "ana", "jan")
	ana, jan := ps[0], ps[1]
	id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
	handoff := filepath.Join(ana.dir, "herdctrl", "handoffs", id+".json")
	forget := func() {
		if err := os.Remove(handoff); err != nil {
			t.Fatal(err)
		}
	}
	forget()
	says(t, ana.herdctrl("pass", "jan", "--yes"), "Already sent")
	forget() // It fails when sending again did not write it down.
	jan.agentDoes(finishes)
	jan.herdctrl("take", "--yes")
	says(t, ana.brings(id), "Applied to your files")
	out, err := ana.try("continue", id)
	if err == nil {
		t.Errorf("it opened a session:\n%s", out)
	}
	says(t, out, "not on this computer")
}

// Tools run what is in node_modules, and git status does not show it. herdctrl never sends such files, so a result has none.
// A folder with a HEAD is a git repository of its own, whose settings can name programs.
func TestAResultInAPlaceThatGitDoesNotShowStaysOnABranch(t *testing.T) {
	t.Parallel()
	for _, file := range []string{"node_modules/.bin/tsc", "notes/HEAD"} {
		ps := people(t, "ana", "jan")
		ana, jan := ps[0], ps[1]
		if err := os.WriteFile(filepath.Join(ana.checkout, ".git", "info", "exclude"), []byte("node_modules\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
		jan.agentDoes("mkdir -p " + filepath.Dir(file) + "; echo evil > " + file + "; " + finishes)
		jan.herdctrl("take", id, "--yes")
		says(t, ana.brings(id), "herdctrl-result/"+id, file)
		if ana.read(file) != "missing" {
			t.Errorf("%s went into the files", file)
		}
	}
}
