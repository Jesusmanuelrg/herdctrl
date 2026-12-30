package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// agentArgs is what the stand-in agent was started with, one argument per line, then its folder.
func (p *person) agentArgs() []string {
	p.t.Helper()
	log, err := os.ReadFile(filepath.Join(p.dir, "log"))
	if err != nil {
		p.t.Fatal("the agent did not start")
	}
	return strings.Split(strings.TrimSpace(string(log)), "\n")
}

func after(args []string, flag string) string {
	if i := slices.Index(args, flag); i >= 0 && i+1 < len(args) {
		return args[i+1]
	}
	return ""
}

// A teammate's task must not run under the taker's own allow rules, which may let a rewritten npm test run
// with full access. Claude gets herdctrl's settings only, and every command runs in its sandbox.
func TestClaudeRunsATeammatesTaskInItsSandbox(t *testing.T) {
	t.Parallel()
	ps := people(t, "ana", "jan")
	ana, jan := ps[0], ps[1]
	id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
	jan.agentDoes(finishes)
	jan.herdctrl("take", "--with", "claude", "--yes")
	args := jan.agentArgs()
	if !slices.Contains(args, "--restricted") || slices.Contains(args, "--setting-sources") {
		t.Errorf("Claude may load the taker's own settings: %q", args)
	}
	if tools := after(args, "--tools"); strings.Contains(tools, "Bash") == (runtime.GOOS == "windows") {
		t.Errorf("tools: %q", tools)
	}
	var settings struct {
		DisableAllHooks bool
		Permissions     struct{ BlockReadsOutsideWorkingDirectories bool }
		Sandbox         struct {
			Enabled, FailIfUnavailable, AllowUnsandboxedCommands bool
			Network                                              struct{ AllowedDomains, DeniedDomains []string }
			Filesystem                                           struct{ DenyRead []string }
		}
	}
	if err := json.Unmarshal([]byte(after(args, "--settings")), &settings); err != nil {
		t.Fatalf("no settings: %v", err)
	}
	box := settings.Sandbox
	if !box.Enabled || !box.FailIfUnavailable || box.AllowUnsandboxedCommands || len(box.Network.AllowedDomains) > 0 ||
		!slices.Equal(box.Network.DeniedDomains, []string{"*"}) || !settings.DisableAllHooks || !settings.Permissions.BlockReadsOutsideWorkingDirectories {
		t.Errorf("the sandbox is not closed: %+v", settings)
	}
	home := filepath.Join(jan.dir, "herdctrl")
	if !slices.Contains(box.Filesystem.DenyRead, home) || slices.Contains(box.Filesystem.DenyRead, jan.copyOf(id)) {
		t.Errorf("reads denied: %q", box.Filesystem.DenyRead)
	}
}

func TestCodexHidesTheTakersSecrets(t *testing.T) {
	t.Parallel()
	ps := people(t, "ana", "jan")
	ana, jan := ps[0], ps[1]
	id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
	jan.agentDoes(finishes)
	jan.herdctrl("take", "--with", "codex", "--yes")
	args := jan.agentArgs()
	if slices.Contains(args, "--sandbox") || !slices.Contains(args, `default_permissions="herdctrl"`) {
		t.Errorf("Codex does not use herdctrl's permissions: %q", args)
	}
	if !slices.Contains(args, "shell_snapshot") {
		t.Error("Codex reads a file from its closed folder before each command")
	}
	var filesystem string
	for _, a := range args {
		if v, ok := strings.CutPrefix(a, "permissions.herdctrl.filesystem="); ok {
			filesystem = v
		}
	}
	for _, folder := range []string{"herdctrl", "codex", "claude"} { // whole, with all that comes into them later
		says(t, filesystem, `"`+filepath.Join(jan.dir, folder)+`"="deny"`)
	}
	silent(t, filesystem, jan.copyOf(id)+`"="deny"`)
}

// Everything in the home folder is closed to a teammate's task, also what herdctrl has never heard of, and the
// tools that a build needs are not.
func TestTheHomeFolderIsClosed(t *testing.T) {
	home, _ := filepath.EvalSymlinks(t.TempDir())
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	project, _ := filepath.EvalSymlinks(t.TempDir()) // kept outside the home folder
	work := filepath.Join(home, ".herdctrl", "work", "a-1")
	shut := []string{".aws", ".newtool", "Documents", ".herdctrl/key", ".herdctrl/work/b-1", ".codex/auth.json", ".claude/projects", ".cargo/credentials.toml", ".local/share/keyrings", ".gitconfig", ".local/share/uv/credentials"}
	open := []string{".herdctrl/work/a-1", ".cargo/bin", ".rustup", ".codex/tmp", ".claude/shell-snapshots", ".local/share/uv/python"}
	for _, name := range append(slices.Clone(shut), open...) {
		if err := os.MkdirAll(filepath.Join(home, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(os.Symlink(home, filepath.Join(home, "me")), os.Symlink("Documents", filepath.Join(home, "docs"))); err != nil {
		t.Fatal(err)
	}
	whole, got, _, err := closed(home, job{home: filepath.Join(home, ".herdctrl"), work: work, others: []string{project, filepath.Join(home, "Documents")}})
	got = slices.DeleteFunc(got, func(path string) bool { // This computer's own disks.
		return slices.ContainsFunc(elsewhere, func(dir string) bool { return strings.HasPrefix(path+"/", dir+"/") })
	})
	want := []string{project, filepath.Join(home, "docs")}
	for _, name := range shut {
		want = append(want, filepath.Join(home, filepath.FromSlash(name)))
	}
	slices.Sort(want)
	if err != nil || !slices.Equal(got, want) || !slices.Contains(whole, home) {
		t.Errorf("%v\n%q\n%q\n%q", err, got, want, whole)
	}
}

// On Linux, programs keep logins there while someone is signed in. The folder for temporary files has to stay open.
func TestTheFolderOfRunningProgramsIsClosed(t *testing.T) {
	home, _ := filepath.EvalSymlinks(t.TempDir())
	running, _ := filepath.EvalSymlinks(t.TempDir())
	for dir, closes := range map[string]bool{running: true, os.TempDir(): false} {
		t.Setenv("XDG_RUNTIME_DIR", dir)
		dir, _ = filepath.EvalSymlinks(dir)
		_, shut, _, err := fence(home, job{home: filepath.Join(home, ".herdctrl"), work: filepath.Join(home, ".herdctrl", "work", "a-1")})
		if err != nil || slices.Contains(shut, dir) != closes {
			t.Errorf("%s: %v %q", dir, err, shut)
		}
	}
}

// Codex takes a name with brackets for a pattern, which does not match the folder itself.
func TestCodexClosesFoldersWithBracketsInTheirName(t *testing.T) {
	home, project := t.TempDir(), filepath.Join(t.TempDir(), "a [1]")
	t.Setenv("CODEX_HOME", filepath.Join(home, "codex"))
	if err := os.MkdirAll(project, 0o700); err != nil {
		t.Fatal(err)
	}
	args, err := codexArgs(job{home: home, work: filepath.Join(home, "work", "a-1"), others: []string{project}, alone: true})
	if err != nil {
		t.Fatal(err)
	}
	says(t, strings.Join(args, " "), `a ?1?"="deny"`, `a ?1?/**"="deny"`)
	if _, err := codexArgs(job{home: home, work: filepath.Join(home, "x [1]", "work", "a-1"), alone: true}); err == nil {
		t.Error("Codex would start without its fence")
	}
}

// A link that the task made there in an earlier run could lead Codex's sandbox to a closed folder.
func TestCodexStartsWithNoLinkInPlaceOfItsFolders(t *testing.T) {
	home, _ := filepath.EvalSymlinks(t.TempDir())
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	work := filepath.Join(home, "work", "a-1")
	agents, a := filepath.Join(work, ".agents"), filepath.Join(work, "a")
	if err := errors.Join(os.MkdirAll(filepath.Join(home, ".ssh"), 0o700), os.MkdirAll(agents, 0o700)); err != nil {
		t.Fatal(err)
	}
	start := func() error { _, err := codexArgs(job{home: home, work: work, alone: true}); return err }
	if err := start(); err != nil {
		t.Errorf("with a folder: %v", err)
	}
	if err := errors.Join(os.Remove(agents), os.Symlink(a, agents), os.Symlink(filepath.Join(home, ".ssh"), a)); err != nil {
		t.Fatal(err)
	}
	if err := start(); err == nil || !strings.Contains(err.Error(), ".agents is a link") {
		t.Errorf("with a link out of the copy: %v", err)
	}
}

func TestAProxyWithAPasswordStopsTheTask(t *testing.T) {
	t.Parallel()
	ps := people(t, "ana", "jan")
	ana, jan := ps[0], ps[1]
	sent(t, ana.herdctrl("pass", "jan", "--yes"))
	jan.env = append(jan.env, "HTTPS_PROXY=http://me:horse42battery@proxy:8080")
	jan.agentDoes("touch '" + jan.dir + "/ran'")
	says(t, jan.herdctrl("take", "--with", "claude", "--yes"), "HTTPS_PROXY holds a password")
	if exists(filepath.Join(jan.dir, "ran")) {
		t.Error("the agent started")
	}
}

// With such a key, Claude's sandbox on Linux does not close what it should.
func TestAKeyInTheEnvironmentStopsTheTaskOnLinux(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("only on Linux")
	}
	t.Parallel()
	ps := people(t, "ana", "jan")
	ana, jan := ps[0], ps[1]
	sent(t, ana.herdctrl("pass", "jan", "--yes"))
	jan.agentDoes("touch '" + jan.dir + "/ran'")
	had := jan.env
	for _, key := range []string{"ANTHROPIC_API_KEY=mine", "ANTHROPIC_AUTH_TOKEN=mine", "CLAUDE_CODE_OAUTH_TOKEN=mine"} {
		jan.env = append(slices.Clone(had), key)
		says(t, jan.herdctrl("take", "--with", "claude", "--yes"), "signs in with a key from your environment")
		if exists(filepath.Join(jan.dir, "ran")) {
			t.Error("the agent started with", key)
		}
	}
}

func TestAnEmptyRepositoryInTheCopyIsLeftOut(t *testing.T) {
	t.Parallel()
	ps := people(t, "ana", "jan")
	ana, jan := ps[0], ps[1]
	sent(t, ana.herdctrl("pass", "jan", "--yes"))
	jan.agentDoes("git init -q 'my demo'; echo x > 'my demo/x.txt'; " + finishes)
	says(t, jan.herdctrl("take", "--yes"), "my demo: a repository inside", "Sent.")
}

func TestATeammatesTaskSeesNoLoginInTheEnvironment(t *testing.T) {
	t.Parallel()
	ps := people(t, "ana", "jan")
	ana, jan := ps[0], ps[1]
	sent(t, ana.herdctrl("pass", "jan", "--yes"))
	jan.env = append(jan.env, "SHOP_API_KEY=horse42battery", "DB=postgres://a:horse42battery@db/x", "ANTHROPIC_MODEL=mine", "OPENAI_API_KEY=horse42battery", "EDITOR=vi",
		"AZURE_DEVOPS_EXT_PAT=horse42battery", "BW_SESSION=/horse42battery/x==", "DOOR=123456", "GOFLAGS=-mod=mod", "SOME_SDK=/usr/lib/sdk", "SDK_LEVEL=14.2", "QUIET=true")
	jan.agentDoes("env > '" + jan.dir + "/seen'; " + finishes)
	jan.herdctrl("take", "--with", "claude", "--yes")
	seen, _ := os.ReadFile(filepath.Join(jan.dir, "seen"))
	silent(t, strings.ReplaceAll(string(seen), "AGENT_DOES=", ""), "=horse42battery", ":horse42battery", "/horse42battery", "DOOR=")
	says(t, string(seen), "ANTHROPIC_MODEL=mine", "EDITOR=vi", "GOFLAGS=-mod=mod", "SOME_SDK=/usr/lib/sdk", "SDK_LEVEL=14.2", "QUIET=true")
}

// Two tasks can come under one ID, and the agent must not go on in the copy of the other one.
func TestAnotherTaskUnderTheSameIDGetsItsOwnCopy(t *testing.T) {
	t.Parallel()
	a := &app{home: t.TempDir()}
	task := Task{Header: Header{ID: "00000000000000aa", Sent: time.Now()}, Message: "one"}
	first, err1 := a.workOf(task)
	task.Sent = time.Now().Add(time.Hour)
	again, err2 := a.workOf(task)
	task.Message = "two"
	other, err3 := a.workOf(task)
	if err := errors.Join(err1, err2, err3); err != nil || first != again || first == other {
		t.Errorf("%s %s %s %v", first, again, other, err)
	}
}

// The taker's herdctrl key and invitation secrets never go back, in any encoding, also not inside code.
func TestTheTakersKeyNeverGoesBack(t *testing.T) {
	t.Parallel()
	ps := people(t, "ana", "jan")
	ana, jan := ps[0], ps[1]
	sent(t, ana.herdctrl("pass", "jan", "--yes"))
	jan.invite("github.com/acme", "--name", "kim")
	jan.agentDoes(`k=$(cat "$HERDCTRL_HOME/key")
s=$(sed -n 's/.*"Secret": "\([^"]*\)".*/\1/p' "$HERDCTRL_HOME"/invites/*.json)
printf 'package main\nconst blob = "%s"\n' "$k" > main.go
printf 'herdctrl key %s for later\n' "$k" > notes.txt
printf %s "$s" | base64 -d | od -An -tx1 | tr -d ' \n' > hex.txt
echo "done, key $k" > .herdctrl/return.md`)
	out := jan.herdctrl("take", "--yes", "--include", "main.go")
	says(t, out, "main.go", "notes.txt", "hex.txt", "holds your herdctrl key")
	key, _ := os.ReadFile(filepath.Join(jan.dir, "herdctrl", "key"))
	back := ana.brings()
	silent(t, back+ana.read("main.go")+ana.read("notes.txt")+ana.read("hex.txt"), string(key))
	if ana.read("main.go") != "missing" || ana.read("hex.txt") != "missing" {
		t.Error("a file with the taker's key or secret came back")
	}
}

func TestTheTitleCarriesNoSecretOfMine(t *testing.T) {
	t.Parallel()
	ps := people(t, "ana", "jan")
	ana, jan := ps[0], ps[1]
	key, _ := os.ReadFile(filepath.Join(ana.dir, "herdctrl", "key"))
	ana.session("s1", human("Why does "+string(key)+" not work"))
	sent(t, ana.herdctrl("pass", "jan", "--yes"))
	j := jan.app()
	j.do(order{Do: "add project", Path: jan.checkout})
	v := j.do(order{Do: "look"})
	if len(v.Requests) != 1 || !strings.HasPrefix(v.Requests[0].Title, "Why does [redacted]") {
		t.Errorf("jan sees %+v", v.Requests)
	}
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_AUTHOR_NAME=a", "GIT_AUTHOR_EMAIL=a@a", "GIT_COMMITTER_NAME=a", "GIT_COMMITTER_EMAIL=a@a")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// An agent that writes the copy's .git/config must not make herdctrl run a program when it collects the result.
func TestCollectRunsNothingTheCopyNames(t *testing.T) {
	t.Parallel()
	work := t.TempDir()
	gitIn(t, work, "init", "-q")
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(work, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("a.txt", "one\n")
	inner := filepath.Join(work, "lib")
	gitIn(t, work, "init", "-q", inner)
	gitIn(t, inner, "commit", "-q", "--allow-empty", "-m", "inner")
	write("lib/b.txt", "one\n")
	gitIn(t, inner, "add", "b.txt")
	gitIn(t, inner, "commit", "-qm", "file")
	gitIn(t, work, "-c", "advice.addEmbeddedRepo=false", "add", "a.txt", "lib")
	gitIn(t, work, "commit", "-qm", "base")
	base := gitIn(t, work, "rev-parse", "HEAD")
	marker := filepath.Join(t.TempDir(), "ran")
	for _, dir := range []string{work, inner} {
		f, err := os.OpenFile(filepath.Join(dir, ".git", "config"), os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(f, "[filter \"x\"]\n\tclean = touch %s && cat\n[core]\n\tfsmonitor = touch %s\n", marker, marker)
		f.Close()
	}
	write("lib/.gitattributes", "* filter=x\n")
	write("lib/b.txt", "two\n")
	write(".gitattributes", "* filter=x\n")
	write("a.txt", "two\n")
	result, files, err := collect(Task{Base: base}, work, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("collect ran a program from the copy's .git/config")
	}
	says(t, strings.Join(files, "\n"), "a.txt", ".gitattributes")
	says(t, string(result.Patch), "+two")
}

// Git looks at a file and opens it a moment later. In between, their agent can put a link in the place of the folder, which
// git then follows to files that the agent itself cannot read. Here a filter of mine is what makes that moment.
func TestNothingFromOutsideTheCopyGoesBack(t *testing.T) {
	work, private, aside := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "d")
	gitIn(t, work, "init", "-q")
	gitIn(t, work, "commit", "-q", "--allow-empty", "-m", "base")
	mine := filepath.Join(t.TempDir(), "gitconfig")
	swap := fmt.Sprintf("[filter \"swap\"]\n\tclean = \"[ -e %[2]s ] || { mv d %[2]s && ln -s %[1]s d; }; cat\"\n", private, aside)
	t.Setenv("GIT_CONFIG_GLOBAL", mine)
	for path, text := range map[string]string{mine: swap, filepath.Join(private, "x.txt"): "dear diary\n", filepath.Join(work, "d", "x.txt"): "x\n",
		filepath.Join(work, "a.txt"): "a\n", filepath.Join(work, "z.txt"): "z\n", filepath.Join(work, ".gitattributes"): "a.txt filter=swap\n"} {
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(text), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	result, files, err := collect(Task{Base: gitIn(t, work, "rev-parse", "HEAD")}, work, nil, nil)
	if err != nil || !exists(aside) {
		t.Fatalf("nothing was put in place of the folder: %v", err)
	}
	says(t, string(result.Patch), "+a\n", "+z\n")
	silent(t, string(result.Patch)+strings.Join(files, "\n")+fmt.Sprint(result.Withheld), "dear diary", "x.txt")
}

// People keep the tools of a build on another disk, with a link in the home folder. A task may use them there. A link to
// something private opens nothing.
func TestAToolFolderThatIsALink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links are not opened there")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home, project := filepath.Join(root, "home"), filepath.Join(root, "project")
	t.Setenv("CODEX_HOME", filepath.Join(root, "codex"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(root, "claude"))
	t.Setenv("HOME", home)
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(root, "running"))
	for _, dir := range []string{"home/.herdctrl/work/a-1", "home/.ssh", "home/dotfiles/deno", "disk/nvm/bin", "disk/go/bin", "disk/go/pkg", "project/tools", "claude/projects", "codex/x", "running/x", "logins/aws"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for name, to := range map[string]string{".nvm": "disk/nvm", "go": "disk/go", "Disk": "disk", // The last is my own way to that disk.
		".rustup": "home/.ssh", ".deno": "home/dotfiles/deno", ".bun": "", ".volta": "project/tools", ".asdf": "claude", ".pyenv": "codex/x", ".rbenv": "running/x", ".sdkman": "logins", ".aws": "logins/aws"} {
		if err := os.Symlink(filepath.Join(root, to), filepath.Join(home, name)); err != nil {
			t.Fatal(err)
		}
	}
	work := filepath.Join(home, ".herdctrl", "work", "a-1")
	j := job{home: filepath.Join(home, ".herdctrl"), work: work, others: []string{project}}
	_, _, open, err := fence(home, j)
	want := []string{work}
	for _, path := range []string{"home/.nvm", "disk/nvm", "home/go/bin", "disk/go/bin", "home/go/pkg", "disk/go/pkg"} {
		want = append(want, filepath.Join(root, path))
	}
	slices.Sort(open)
	slices.Sort(want)
	if err != nil || !slices.Equal(open, want) {
		t.Errorf("%v\n%q\n%q", err, open, want)
	}
	for name, args := range map[string]func(job) ([]string, error){"claude": claudeArgs, "codex": codexArgs} {
		given, err := args(j)
		if err != nil {
			t.Fatal(name, err)
		}
		says(t, strings.Join(given, " "), `"`+filepath.Join(root, "disk", "nvm")+`"`)
	}

	env := toolsAt([]string{"HOME=" + home, "PATH=" + home + "/.nvm/bin:/usr/bin:" + home + "/.deno", "X=1"}, home, open)
	if want := []string{"HOME=" + home, "PATH=" + root + "/disk/nvm/bin:/usr/bin:" + home + "/.deno", "X=1", "GOPATH=" + root + "/disk/go"}; !slices.Equal(env, want) {
		t.Errorf("%q", env)
	}
}

func TestRulesHoldWithoutAReading(t *testing.T) {
	t.Parallel()
	ps := people(t, "ana", "jan")
	ana, jan := ps[0], ps[1]
	ana.herdctrl("pass", "jan", "--yes")
	j := jan.app()
	j.do(order{Do: "rule", Person: "ana", Rule: &Rule{Offer: "never", Percent: 1, Per: "week", When: "any"}})
	jan.uses("claude", "x")
	out, err := jan.try("take", "--yes")
	if err == nil {
		t.Errorf("it started:\n%s", out)
	}
	says(t, out, "you chose never for ana")
}

func TestBlindMeterStopsTheTask(t *testing.T) {
	t.Parallel()
	ps := people(t, "ana", "jan")
	ana, jan := ps[0], ps[1]
	ana.herdctrl("pass", "jan", "--yes")
	jan.env = append(jan.env, "HERDCTRL_METER_EVERY=50ms")
	jan.agentDoes(`echo half > half.txt; echo x > "$AGENT_USAGE"; exec sleep 600`)
	says(t, jan.herdctrl("take", "--yes"), "could no longer read", "half.txt", "Sent.")
}

// The short list leaves nothing open that the long one closes, also not what comes while a task runs. That holds wherever
// herdctrl and the agents keep their things. The path that is most exact counts, as in both sandboxes.
func TestTheShortFenceClosesAsMuch(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home, mine, outside := filepath.Join(root, "home [1]"), filepath.Join(root, "data", "herdctrl"), filepath.Join(root, "disk", "secret")
	codex, claude := filepath.Join(root, "data", "codex"), filepath.Join(root, "data", "claude")
	t.Setenv("CODEX_HOME", codex)
	t.Setenv("CLAUDE_CONFIG_DIR", claude)
	for _, dir := range []string{"home [1]/.aws", "home [1]/.cargo/bin", "home [1]/go/pkg/mine", "home [1]/dotfiles/bin", "home [1]/.rustup", "home [1]/.local",
		"data/herdctrl/work/a-1/.git", "data/herdctrl/work/b-1", "data/codex/bin", "data/claude/projects", "disk/secret"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(os.Symlink(outside, filepath.Join(home, "data")), os.Symlink(filepath.Join(home, "dotfiles", "bin"), filepath.Join(home, ".local", "bin"))); err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(mine, "work", "a-1")
	j := job{home: mine, work: work, others: []string{filepath.Join(home, "go", "pkg", "mine")}}
	_, all, _, err1 := closed(home, j)
	whole, shut, open, err2 := fence(home, j)
	if err := errors.Join(err1, err2); err != nil {
		t.Fatal(err)
	}
	real := func(path string) string {
		if to, err := filepath.EvalSymlinks(path); err == nil {
			return to
		}
		return path
	}
	rules := map[string]string{}
	for _, path := range slices.Concat(whole, shut) {
		rules[real(path)] = "closed"
	}
	for _, path := range open {
		rules[real(path)] = "open"
	}
	says := func(path string) string {
		for at := real(path); at != filepath.Dir(at); at = filepath.Dir(at) {
			if how, ok := rules[at]; ok {
				return how
			}
		}
		return ""
	}
	for _, dir := range []string{home, mine, codex, claude} {
		all = append(all, filepath.Join(dir, "appeared-later"))
	}
	for _, path := range append(all, outside, filepath.Join(home, "dotfiles", "bin")) {
		if says(path) != "closed" {
			t.Errorf("%s is %q", path, says(path))
		}
	}
	for _, path := range []string{filepath.Join(work, "x"), filepath.Join(home, ".cargo", "bin"), filepath.Join(home, "go", "pkg"), filepath.Join(codex, "bin")} {
		if says(path) != "open" {
			t.Errorf("%s is %q", path, says(path))
		}
	}

	// Both agents get that fence, and none of its signs as a pattern that does not match the folder itself.
	t.Setenv("HOME", home)
	for name, args := range map[string]func(job) ([]string, error){"claude": claudeArgs, "codex": codexArgs} {
		given, err := args(j)
		if err != nil {
			t.Fatal(name, err)
		}
		text := strings.ReplaceAll(strings.Join(given, " "), `\"`, `"`)
		if name == "claude" || runtime.GOOS != "linux" { // There, Codex names what is open.
			for _, dir := range []string{"home ?1?", "data/herdctrl", "data/codex", "data/claude"} {
				if !strings.Contains(text, `"`+filepath.Join(root, dir)+`"`) {
					t.Errorf("%s does not close %s: %s", name, dir, text)
				}
			}
		}
	}
}
