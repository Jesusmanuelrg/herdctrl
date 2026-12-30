package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"herdctrl/internal/check"
)

const startPrompt = `You are finishing a task that a teammate started. Read .herdctrl/task.md, every .herdctrl/answer-*.md, and CLAUDE.md and AGENTS.md if they exist.
If .herdctrl/summary.md exists, the work already began here: read it, look at the changed files and continue.
Otherwise first write .herdctrl/summary.md with the goal, what is done, what is next and what is unclear. Then stop, so I can read it before you go on.
When the task is finished, write .herdctrl/return.md with what changed, the tests you ran with their results, and open questions.
Put no secrets in these notes. This copy has no remote, so do not push. Use paths relative to this folder.`

// alonePrompt starts a task with nobody at the computer. The agent can still ask the sender, who replies from afar.
const alonePrompt = `You are finishing a task that a teammate started. Nobody is at this computer, so nobody can answer you here or allow a command that is refused.
Run each command on its own, because a long chain of them can be refused. If the tests are refused that way, run only them, in the shortest form.
Read .herdctrl/task.md, every .herdctrl/answer-*.md, and CLAUDE.md and AGENTS.md if they exist.
If .herdctrl/summary.md exists, the work already began here: read it, look at the changed files and continue.
Otherwise first write .herdctrl/summary.md with the goal, what is done, what is next and what is unclear. Then go on.
If the task says to ask about something, or you need a decision that only your teammate can make and a wrong guess would waste the work, ask before you finish. First bring .herdctrl/summary.md up to date. Then write one short question, with the choices you see, to .herdctrl/question.md and end your turn. You will be started again with the answer. Otherwise choose the sensible way and mention it in your note.
When the task is finished, write .herdctrl/return.md with what changed and the tests you ran with their results. Write it also when you cannot finish, with the reason. The task is not finished while a question for your teammate is open: that goes to .herdctrl/question.md, and then you write no .herdctrl/return.md yet.
There is no network, so you cannot install anything. Put no secrets in these notes. This copy has no remote, so do not push. Use paths relative to this folder.`

type agent struct{ name, path string }

// agentKind is all that herdctrl knows about one kind of agent. What is empty in its row, it does not have or does not need.
type agentKind struct {
	command, title, maker string

	// lends is the lock. An agent with false never runs a teammate's task, because its maker's terms forbid sharing what a plan
	// gives. On the day they allow it, this one word becomes true. Nothing that runs may change it.
	lends bool

	alone     []string // the systems on which its sandbox was proven to hold a stranger's code with nobody there
	oldest    [3]int   // the first version that herdctrl's limits were tried on with nobody there
	lendUsual float64  // percent of its week that I lend before I choose
	resumes   bool     // it can go on by itself when its limit has reset

	folder    func() string // where it keeps the settings, sessions and login of my first plan
	variables []string      // of the environment, which name another place for them
	login     []string      // beginnings of variables that hold a login. They win from the one in its folder
	settings  []string      // beginnings of variables that hold its settings. One of them can open its sandbox

	// The words of its own command. Only an agent that herdctrl can sign in can have more than one plan here, be paid by a
	// company and run on a cloud machine. The others are one person's, on their own computer, also when they lend.
	signIn, signOut, status []string
	out                     func(said []byte, err error) bool // whether its status clearly says that nobody is signed in

	// Its sessions. list gives add each file, of Claude only for the checkout with this encoded path. named says whether a file is
	// of the session with this ID. head reads where the session started, and parse what it holds.
	list  func(home, encoded string, add func(path string, info fs.FileInfo, err error))
	named func(path, id string) bool
	head  func(path string, r io.Reader) (sessionHead, error)
	parse func(io.Reader) (Session, error)

	usage func(ctx context.Context, g agent, dir string) (Usage, error)
	whose func(g agent, u Usage) (p Plan, org string) // none when its maker lets one person use it, so that it is that person's
	lent  func(job) ([]string, error)                 // what it starts with for a teammate's task
	hint  string                                      // one more thing for it to know with nobody there
	tell  []string                                    // what comes before a message that it starts with

	// resume opens an old session with the message that follows. Without it, a new session goes on, which hears of the old one.
	resume func(plan, session string) []string
}

// agents are the ones herdctrl knows. It is filled in later, because what a row names looks into the table itself.
var agents map[string]agentKind

func init() {
	agents = map[string]agentKind{
		"claude": {command: "claude", title: "Claude", maker: "Anthropic", lends: true,
			alone: []string{"darwin", "linux"}, oldest: [3]int{2, 1, 354}, lendUsual: 30, resumes: true,
			folder:    func() string { return folder("CLAUDE_CONFIG_DIR", ".claude") },
			variables: []string{"CLAUDE_CONFIG_DIR"}, login: []string{"ANTHROPIC_", "CLAUDE_CODE_OAUTH_"},
			signIn: []string{"auth", "login"}, signOut: []string{"auth", "logout"}, status: []string{"auth", "status"}, out: claudeOut,
			list: claudeSessions, named: claudeNamed, head: claudeHead, parse: parseClaude,
			usage: claudeUsage, whose: claudeWhose, lent: claudeArgs, resume: claudeResume},
		"codex": {command: "codex", title: "Codex", maker: "OpenAI", lends: true,
			alone: []string{"darwin", "linux"}, oldest: [3]int{0, 179, 0}, lendUsual: 25, resumes: true,
			folder:    func() string { return folder("CODEX_HOME", ".codex") },
			variables: []string{"CODEX_HOME"}, login: []string{"OPENAI_API_KEY", "CODEX_API_KEY"},
			signIn: []string{"login"}, signOut: []string{"logout"}, status: []string{"login", "status"}, out: codexOut,
			list: codexSessions, named: codexNamed, head: codexHead, parse: parseCodex,
			usage: codexUsage, whose: codexWhose, lent: codexArgs,
			resume: func(_, session string) []string { return []string{"resume", session} }},
		"gravity": {command: "agy", title: "Antigravity", maker: "Google", lends: false,
			alone: []string{"linux"}, oldest: [3]int{1, 6, 4},
			folder:   func() string { return filepath.Join(userHome(), ".gemini", "antigravity-cli") },
			settings: []string{"ANTIGRAVITY_", "AGY_"},
			list:     gravitySessions, named: func(path, id string) bool { return gravityID(path) == id }, head: gravityHead, parse: parseGravitySession,
			usage: gravityUsage, lent: gravityArgs, hint: gravityAlone, tell: []string{"--prompt-interactive"}},
		"muse": {command: "muse", title: "Muse", maker: "Meta", lends: false, resumes: true,
			folder:    func() string { return museFolders()[0] },
			variables: []string{"XDG_DATA_HOME", "XDG_CONFIG_HOME"}, settings: []string{"MUSE_"}, out: museOut,
			list: museSessions, named: func(path, id string) bool { return museID(path) == id }, head: museHead, parse: parseMuse,
			usage: museUsage, lent: museLent, tell: museOff},
	}
}

// about is the kind of agent that a plan is of. For no agent it is empty.
func about(plan string) agentKind { return agents[agentOf(plan)] }

func lends(plan string) bool { return about(plan).lends }

func signsIn(plan string) bool { return about(plan).signIn != nil }

// isPlan says whether a plan can have this name: the agent's, with a number from the second one on.
func isPlan(name string) bool {
	_, ok := agents[agentOf(name)]
	return ok && (first(name) || signsIn(name) && len(name) == len(agentOf(name))+1)
}

func neverLends(plan string) error {
	known := about(plan)
	return sorryf("a teammate's task never runs on %s, because %s's terms do not allow sharing it", known.title, known.maker)
}

func findAgent(name string) (agent, error) {
	if !slices.Contains(planNames(), name) {
		return agent{}, sorry("--with takes claude or codex")
	}
	return program(name)
}

// program is the agent of a plan on this computer, also of a plan that I am only adding.
func program(name string) (agent, error) {
	path, err := lookAgent(about(name).command)
	if err != nil {
		return agent{}, sorryf("%s is not installed here", about(name).title)
	}
	return agent{name, path}, nil
}

// command is the agent's own one, as the plan that g is. It is over soon after ctx, also when something that it started holds on.
func (g agent) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, g.path, args...)
	cmd.Env, cmd.WaitDelay = planEnv(g.name, os.Environ()), time.Second
	return cmd
}

var versionIn = regexp.MustCompile(`(\d+)\.(\d+)\.(\d+)`)

func notTried(plan string) error {
	return sorryf("%s with a teammate's task is not tried on this system yet", title(plan))
}

// mayAlone says why an agent starts nothing by itself on this system, whatever its version.
func (g agent) mayAlone() error {
	switch alone := about(g.name).alone; {
	case runtime.GOOS == "windows":
		return sorry("no sandbox on Windows is proven yet")
	case len(alone) == 0:
		return sorryf("%s starts only with you there, because its sandbox lets a task read your home folder", g.title())
	case !slices.Contains(alone, runtime.GOOS):
		return sorryf("%s starts only with you there, because its sandbox is not proven on this system yet", g.title())
	}
	return nil
}

func (g agent) tried() error {
	if err := g.mayAlone(); err != nil {
		return err
	}
	want := about(g.name).oldest
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	out, err := g.command(ctx, "--version").Output()
	if m := versionIn.FindStringSubmatch(string(out)); err == nil && m != nil {
		var have [3]int
		for i := range have {
			have[i], _ = strconv.Atoi(m[i+1])
		}
		if slices.Compare(have[:], want[:]) >= 0 {
			return nil
		}
	}
	return sorryf("%s starts by itself only from version %d.%d.%d. Update it", g.title(), want[0], want[1], want[2])
}

var errQuit = sorry("herdctrl was told to stop this task")

// job is a teammate's task as an agent runs it. Alone means that nobody is there to talk to the agent, until quit closes.
type job struct {
	home, work, model string
	plan              string       // mine that pays for it
	others            []string     // my own projects, which it must not read
	meter             func() bool  // says whether it has used enough
	save              func() bool  // sends what is done so far, and says whether the task is over here
	says              *check.Heard // what the agent's own program reports. It is missing when I sit at its terminal
	alone             bool
	quit              <-chan struct{}
}

// start runs a teammate's task until the agent ends, or until the meter or a save stops it.
func (g agent) start(j job) (stopped bool, err error) {
	if !lends(g.name) {
		return false, neverLends(g.name)
	}
	j.plan = g.name
	prompt := startPrompt
	if j.alone {
		prompt = alonePrompt + about(g.name).hint
	}
	args, err := about(g.name).lent(j)
	if err != nil {
		return false, err
	}
	_, _, open, err := fence(userHome(), j)
	if err != nil {
		return false, err
	}
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); strings.HasSuffix(strings.ToLower(name), "_proxy") && refusedContent(".env", []byte(kv)) != "" {
			return false, sorryf("%s holds a password, which a teammate's task could read. Set a proxy address without one first", name)
		}
	}
	env := lentEnv(g.name)
	if runtime.GOOS == "linux" && slices.Contains(env, hidesLogin) {
		return false, sorry("Claude Code signs in with a key from your environment here, such as ANTHROPIC_API_KEY. On Linux its sandbox then leaves other disks open to a teammate's task. Remove the key from the environment, and sign in with claude instead")
	}
	cmd := exec.Command(g.path, append(args, prompt)...)
	cmd.Dir, cmd.Env = j.work, toolsAt(env, userHome(), open)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	var over <-chan struct{}
	if j.alone {
		cmd.Stdout, over = j.says, j.says.Over
		defer j.says.Done()
		ownGroup(cmd)
	} else {
		cmd.Stdin = os.Stdin
	}
	// Ctrl-C in the agent must not end herdctrl before it offers to send the result.
	interrupts := make(chan os.Signal, 1)
	signal.Notify(interrupts, os.Interrupt)
	defer signal.Stop(interrupts)
	if err := cmd.Start(); err != nil {
		return false, err
	}
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	reading, enough := false, make(chan bool, 1)
	for {
		quit, stop := false, false
		next := time.After(meterEvery())
		if reading {
			next = nil
		}
		select {
		case err = <-ended:
			if j.alone { // It may have left something running, which could still change the notes.
				end(cmd, true)
			}
			if reading { // One reading at a time.
				<-enough
			}
			j.meter()
			return false, err
		case <-j.quit:
			quit = true
		case <-over: // Each request more could harm the account.
			stop = true
		case <-next: // A reading can take long, and the agent must still end when I say so.
			reading = true
			go func() { enough <- j.meter() || j.save() }()
		case stop = <-enough:
			reading = false
		}
		if !quit && !stop {
			continue
		}
		wait := 10 * time.Second
		if !end(cmd, false) { // Windows cannot ask, so the agent ends now.
			wait = 0
		}
		select {
		case <-ended:
		case <-time.After(wait):
			end(cmd, true)
			<-ended
		}
		if reading { // It may still save, and what goes back next must not meet that.
			<-enough
		} else if quit {
			j.meter()
		}
		if quit {
			return true, errQuit
		}
		if j.alone {
			return true, nil
		}
		// The agent may have left the terminal in its full-screen mode.
		reset := exec.Command("stty", "sane")
		reset.Stdin = os.Stdin
		_ = reset.Run()
		fmt.Print("\x1b[?1049l\x1b[?2004l\x1b[?1000l\x1b[?1006l\x1b[<u\x1b[?25h\x1b[0m\n")
		return true, nil
	}
}

// toolFolders stay readable in the home folder, because builds and tests need them. The folders that also hold a login,
// such as .cargo, are open only in part.
var toolFolders = []string{".local/bin", ".local/lib", ".local/share/claude", ".local/share/uv/python", ".local/share/uv/tools", ".local/share/pnpm", ".local/share/mise/installs", ".local/share/mise/shims", ".local/share/fnm",
	".cache/go-build", ".cache/pip", ".cache/uv", ".cache/pnpm", ".cache/yarn", ".cache/node", ".cache/pre-commit", ".cache/ms-playwright",
	"Library/Caches/go-build", "Library/Caches/pip", "Library/Caches/pnpm", "Library/Caches/Yarn", "Library/Caches/deno", "Library/Caches/ms-playwright",
	"Library/pnpm", "Library/Python", "Library/Developer/Toolchains", "AppData/Local/Programs", "AppData/Local/go-build", "AppData/Local/pnpm", "AppData/Roaming/npm",
	".cargo/bin", ".cargo/env", ".cargo/registry", ".cargo/git", ".rustup", ".nvm", ".npm/_cacache", ".bun", ".deno", ".volta", ".asdf", ".pyenv", ".rbenv",
	".gem/ruby", ".sdkman", ".gradle/caches", ".gradle/wrapper", ".m2/repository", ".nuget/packages", ".dotnet", ".conda/envs", ".conda/pkgs", "miniconda3", "miniforge3",
	"anaconda3", "go/bin", "go/pkg", "scoop/apps", "scoop/shims"}

func userHome() string {
	home, _ := os.UserHomeDir() // An empty one fails in closed.
	return home
}

// elsewhere is where people keep files outside their home folder, and where programs on Linux keep logins while someone is
// signed in.
var elsewhere = []string{"/Volumes", "/Users/Shared", "/mnt", "/media", "/run/media", "/run/user"}

func isUnder(path, dir string) bool {
	return strings.HasPrefix(path, strings.TrimSuffix(dir, string(filepath.Separator))+string(filepath.Separator))
}

func underAny(path string, dirs []string) bool {
	return slices.ContainsFunc(dirs, func(dir string) bool { return path == dir || isUnder(path, dir) })
}

// temporary are the folders that stay open to every command.
func temporary() (dirs []string) {
	for _, dir := range []string{"/tmp", os.TempDir()} {
		if to, err := filepath.EvalSymlinks(dir); err == nil {
			dirs = append(dirs, to)
		}
	}
	return dirs
}

// closed says what a teammate's agent must not read: everything in the home folder, my projects anywhere, other disks,
// and herdctrl's and the agents' folders, but this copy and the tools, which open lists. The folders in whole hold all of
// this that has one place, and shut lists what is closed now, one by one. The folders above the copy stay open in shut,
// because many tools look up where they are.
func closed(user string, j job) (whole, shut, open []string, err error) {
	work := j.work
	if user, err = filepath.EvalSymlinks(user); err != nil {
		return nil, nil, nil, err
	}
	real := func(path string) string {
		if to, err := filepath.EvalSymlinks(path); err == nil {
			return to
		}
		return path
	}
	codex, claude := real(planFolder("codex")), real(planFolder("claude"))
	within := []string{user, j.home, codex, claude}
	for _, dir := range museFolders() { // In the home folder they are closed with the rest of it.
		if dir = real(dir); !isUnder(dir, user) {
			within = append(within, dir)
		}
	}
	if !first(j.plan) {
		if at := real(planFolder(j.plan)); agentOf(j.plan) == "codex" {
			codex = at
		} else {
			claude = at
		}
	}
	// The agents run helpers from their own folders.
	open = []string{work, filepath.Join(codex, "tmp"), filepath.Join(codex, "bin"), filepath.Join(codex, "packages"), filepath.Join(claude, "shell-snapshots")}
	for _, name := range toolFolders {
		open = append(open, filepath.Join(user, filepath.FromSlash(name)))
	}
	holds := func(path string) bool {
		return slices.ContainsFunc(open, func(o string) bool { return isUnder(o, path) })
	}
	places := elsewhere
	if dir := os.Getenv("XDG_RUNTIME_DIR"); filepath.IsAbs(dir) && !slices.Contains(temporary(), real(dir)) {
		places = append(slices.Clone(places), dir)
	}
	var look func(dir string) error
	look = func(dir string) error {
		entries, err := os.ReadDir(dir)
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) && slices.Contains(places, dir) {
			return nil
		}
		for _, e := range entries {
			path := filepath.Join(dir, e.Name())
			if slices.Contains(open, path) {
				continue
			}
			if e.Type()&fs.ModeSymlink != 0 {
				// The sandbox closes what a link points to, which must not be a folder above the copy.
				if to := real(path); slices.Contains(open, to) || holds(to) {
					continue
				}
			} else if holds(path) {
				err = errors.Join(err, look(path))
				continue
			}
			shut = append(shut, path)
		}
		return err
	}
	for _, path := range j.others {
		if path = real(path); exists(path) && !holds(path) && !slices.Contains(open, path) {
			shut = append(shut, path)
		}
	}
	for _, dir := range places {
		if holds(real(dir)) {
			within = append(within, dir)
		} else if exists(dir) { // whole, so that a disk which appears later is closed too
			shut = append(shut, real(dir))
		}
	}
	for _, dir := range within {
		if err := look(dir); err != nil {
			return nil, nil, nil, err
		}
		whole = append(whole, real(dir))
	}
	slices.Sort(whole)
	whole = slices.DeleteFunc(slices.Compact(whole), func(dir string) bool {
		return slices.ContainsFunc(within, func(o string) bool { return isUnder(dir, real(o)) })
	})
	slices.Sort(shut)
	return whole, slices.Compact(shut), slices.DeleteFunc(open, func(path string) bool { return !exists(path) }), nil
}

// fence is what closed says, in the way that a sandbox takes it: the folders in whole are closed with all that comes into
// them later, the paths in open are opened again in there, and shut is what these two would leave open: a path outside those
// folders, a link that leads out of them, and one inside a folder that opens again. It is also short. Codex's sandbox takes
// five seconds for each command with a list of hundreds of paths, and a tenth of one with this.
func fence(user string, j job) (whole, shut, open []string, err error) {
	whole, all, may, err := closed(user, j)
	if err != nil || runtime.GOOS == "windows" { // It is not tried there yet.
		return nil, all, may, err
	}
	for _, path := range may {
		to, err := filepath.EvalSymlinks(path)
		if path == j.work || err == nil && to == path {
			open = append(open, path)
		} else if err == nil && mayOpen(to, slices.Concat(whole, j.others), all) {
			open = append(open, path, to)
		}
	}
	tools := slices.DeleteFunc(slices.Clone(open), func(path string) bool { return path == j.work })
	for _, path := range all {
		to, err := filepath.EvalSymlinks(path)
		if err != nil || !underAny(path, whole) || !underAny(to, whole) || underAny(path, tools) || underAny(to, tools) {
			shut = append(shut, path)
		}
	}
	return whole, shut, open, nil
}

// mayOpen says whether a tool folder that is a link may open where it leads. That must not be in a private folder, and must
// not hold one, or anything else that is shut.
func mayOpen(to string, private, shut []string) bool {
	real := func(paths []string) (all []string) {
		for _, path := range paths {
			if at, err := filepath.EvalSymlinks(path); err == nil {
				all = append(all, at)
			}
		}
		return all
	}
	private = real(append(private, "/run/user", cmp.Or(os.Getenv("XDG_RUNTIME_DIR"), "/run/user")))
	return !underAny(to, private) && !slices.ContainsFunc(append(real(shut), private...), func(path string) bool { return underAny(path, []string{to}) })
}

// toolsAt spells the folders in an environment by where they are, when a tool folder is a link: Claude's sandbox on Linux has
// no links in the home folder. Go and Rust look there without being told, so they are told.
func toolsAt(env []string, user string, open []string) []string {
	real, err := filepath.EvalSymlinks(user)
	if err != nil || runtime.GOOS == "windows" {
		return env
	}
	led := false
	where := func(path string) string {
		to, err := filepath.EvalSymlinks(path)
		if err != nil || !isUnder(path, user) && !isUnder(path, real) || underAny(to, []string{real}) ||
			!slices.ContainsFunc(open, func(dir string) bool { return !isUnder(dir, real) && (underAny(to, []string{dir}) || isUnder(dir, to)) }) {
			return path
		}
		led = true
		return to
	}
	out, has := []string{}, map[string]bool{}
	for _, kv := range env {
		name, value, _ := strings.Cut(kv, "=")
		has[name] = true
		if value != "" && areFolders(value) {
			paths := filepath.SplitList(value)
			for i, path := range paths {
				paths[i] = where(path)
			}
			kv = name + "=" + strings.Join(paths, string(filepath.ListSeparator))
		}
		out = append(out, kv)
	}
	for name, folder := range map[string]string{"GOPATH": "go", "RUSTUP_HOME": ".rustup"} {
		led = false
		if to := where(filepath.Join(user, folder)); led && !has[name] {
			out = append(out, name+"="+to)
		}
	}
	return out
}

const patternSigns = "[]{}*?"

// denied spells a path so that a sandbox which reads these signs as a pattern closes it too. As it is, the pattern would not
// match the folder itself and leave it open.
func denied(paths []string) (all []string) {
	for _, path := range paths {
		if strings.ContainsAny(path, patternSigns) {
			path = strings.Map(func(r rune) rune {
				if strings.ContainsRune(patternSigns, r) {
					return '?'
				}
				return r
			}, path)
			all = append(all, filepath.Join(path, "**"))
		}
		all = append(all, path)
	}
	slices.Sort(all) // Two names can become one, and Codex takes no path twice.
	return slices.Compact(all)
}

var holdsLogin = regexp.MustCompile(`(?i)token|secret|pass|key$|credential|auth`)

// lentNames are the variables that an agent, a build and a test need, and lentValue is what holds no login under any name:
// a switch, a small number or a version.
var (
	lentNames = regexp.MustCompile(`(?i)^(` + strings.Join([]string{
		`USER|USERNAME|LOGNAME|HOMEDRIVE|HOMEPATH|SYSTEMDRIVE|OS|PATHEXT|PROCESSOR_.+|MSYSTEM|WSL_.+|WSLENV`,
		`PATH|TERM|TERM_PROGRAM|COLORTERM|LANG|LANGUAGE|LC_.+|TZ|EDITOR|VISUAL|PAGER|LESS|.+_PROXY`,
		`CLAUDE_.+|CODEX_.+|OPENAI_.+|AWS_PROFILE|AWS_REGION|AWS_DEFAULT_REGION|CLOUD_ML_REGION|API_TIMEOUT_MS|BASH_.+_TIMEOUT_MS`, // the agents' own
		`CC|CXX|CPP|LD|AR|AS|NM|FC|RANLIB|STRIP|MAKE|[A-Z_]*FLAGS|CMAKE_.+|CARGO_(BUILD|TARGET|PROFILE)_.+|RUSTC_WRAPPER|RUSTUP_TOOLCHAIN`,
		`GOOS|GOARCH|GOPROXY|GOPRIVATE|GONOSUMDB|GOSUMDB|GOTOOLCHAIN|GOEXPERIMENT|NODE_ENV|NODE_OPTIONS|PYTHON[A-Z]+|RUBYOPT|RUBYLIB|RAILS_ENV|RACK_ENV`,
		`(JAVA_TOOL|JDK_JAVA|_JAVA)_OPTIONS|(JAVA|MAVEN|GRADLE|SBT)_OPTS|CONDA_DEFAULT_ENV|NIX_PATH|NIX_PROFILES|NIX_LDFLAGS.*|NIX_CFLAGS.*`,
	}, "|") + `)$`)
	lentValue = regexp.MustCompile(`(?i)^(true|false|yes|no|on|off|v?\d{1,3}(\.\d{1,3})*)?$`)
)

// areFolders says whether a value is one path or a list of them. The first folder of each has to be here, because a login
// can begin with a slash too.
func areFolders(value string) bool {
	return !slices.ContainsFunc(filepath.SplitList(value), func(path string) bool {
		if path == "" {
			return false
		}
		disk := filepath.VolumeName(path) + string(filepath.Separator)
		first, _, _ := strings.Cut(strings.TrimPrefix(filepath.Clean(path), disk), string(filepath.Separator))
		return !filepath.IsAbs(path) || !exists(filepath.Join(disk, first))
	})
}

// hidesLogin makes Claude keep its login from the commands of a task. It drops the git setting too, so git does not run there.
// On Linux, Claude 2.1.358 then lets commands write to /mnt, /opt, /tmp and more, whatever its settings close.
const hidesLogin = "CLAUDE_CODE_SUBPROCESS_ENV_SCRUB=1"

// noLogin are settings of Claude that begin like its logins.
var noLogin = regexp.MustCompile(`^ANTHROPIC_([A-Z_]*MODEL[A-Z_]*|BASE_URL)$`)

// lentEnv is what a teammate's task gets of my environment, because its commands can read it: what is known to be of use, and
// what holds no login by the look of it, such as the folder of a tool. So a login under a name that nobody thought of stays
// away. The agent keeps its own login, and is told not to hand it to them.
func lentEnv(plan string) []string {
	// My git settings are closed to the task too, and git stops at settings that it cannot read.
	env := []string{"GIT_CONFIG_GLOBAL=" + os.DevNull}
	for _, kv := range planEnv(plan, cleanEnv()) {
		name, value, _ := strings.Cut(kv, "=")
		begins := func(with string) bool { return strings.HasPrefix(name, with) }
		if slices.ContainsFunc(about(plan).settings, begins) {
			continue
		}
		if slices.ContainsFunc(about(plan).login, begins) {
			env = append(env, kv)
			if agentOf(plan) == "claude" && !noLogin.MatchString(name) {
				env = append(env, hidesLogin)
			}
		} else if name != "GIT_CONFIG_GLOBAL" && !holdsLogin.MatchString(name) && refusedContent(".env", []byte(kv)) == "" &&
			(lentNames.MatchString(name) || lentValue.MatchString(value) || areFolders(value)) {
			env = append(env, kv)
		}
	}
	return env
}

// claudeArgs runs Claude with herdctrl's settings only. The taker's own settings may allow a command for their
// own work, such as npm test, that a teammate's task can rewrite. Every command runs in Claude's sandbox,
// which reads nothing in the home folder but the copy and the tools, writes only in the copy and not its git settings,
// and has no network.
// Where Claude has no sandbox, as on Windows, it gets no tool that runs commands.
// Alone, it asks nobody: its tools are allowed inside those walls, and Claude refuses everything else.
func claudeArgs(j job) ([]string, error) {
	tools := "Bash,Read,Edit,Write,Glob,Grep,Agent"
	if runtime.GOOS == "windows" {
		tools = "Read,Edit,Write,Glob,Grep"
	}
	whole, shut, open, err := fence(userHome(), j)
	if err != nil {
		return nil, err
	}
	closes := denied(slices.Concat(whole, shut))
	if runtime.GOOS == "linux" { // There, a pattern for all that is in a folder would close the copy in it too.
		closes = slices.DeleteFunc(closes, func(path string) bool { return filepath.Base(path) == "**" })
	}
	allow, mode := []string{}, []string{"--permission-mode", "manual"}
	if j.alone {
		allow, mode = strings.Split(strings.TrimSuffix(tools, ",Agent"), ","), []string{"--print", "--output-format", "stream-json", "--verbose", "--permission-mode", "dontAsk", "--permission-prompts", "none"}
	}
	settings, err := json.Marshal(map[string]any{
		"disableAllHooks": true,
		"permissions": map[string]any{
			"blockReadsOutsideWorkingDirectories":  true,
			"blockWritesOutsideWorkingDirectories": true,
			"disableBypassPermissionsMode":         "disable",
			"allow":                                allow,
			"deny":                                 []string{"WebFetch", "WebSearch"},
		},
		"sandbox": map[string]any{
			"enabled": true, "failIfUnavailable": true, "allowUnsandboxedCommands": false,
			"autoAllowBashIfSandboxed": j.alone, "excludedCommands": []string{},
			"network":    map[string]any{"allowedDomains": []string{}, "deniedDomains": []string{"*"}},
			"filesystem": map[string]any{"denyRead": closes, "allowRead": open},
		},
	})
	if err != nil {
		return nil, err
	}
	args := append([]string{"--restricted", "--tools", tools, "--settings", string(settings), "--strict-mcp-config"}, mode...)
	if j.model != "" {
		args = append(args, "--model", j.model)
	}
	return args, nil
}

func meterEvery() time.Duration { return every("HERDCTRL_METER_EVERY", time.Minute) }

// every is how often something happens, which a test can change.
func every(name string, usual time.Duration) time.Duration {
	if d, err := time.ParseDuration(os.Getenv(name)); err == nil && d > 0 {
		return d
	}
	return usual
}

var codexServer = regexp.MustCompile(`^\s*\[\s*mcp_servers\s*\.\s*"?([A-Za-z0-9_-]+)"?\s*[.\]]`)

// around opens all but the folders in whole by name, with what Codex usually opens for writing. On Linux, Codex's sandbox
// opens no tool again in a folder that is closed. And it covers a closed file only until something writes the file anew, and
// no file that comes later. What is not named here is not there at all.
func around(whole []string, work string, shut []string) string {
	var out strings.Builder
	out.WriteString(`":minimal"="read",":tmpdir"="write",":slash_tmp"="write",`)
	for _, name := range []string{".codex", ".agents"} {
		out.WriteString(strconv.Quote(filepath.Join(work, name)) + `="read",`)
	}
	named := map[string]bool{"/proc": true, "/dev": true, "/tmp": true}
	for _, root := range whole {
		for dir := root; dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
			entries, _ := os.ReadDir(filepath.Dir(dir))
			for _, e := range entries {
				path := filepath.Join(filepath.Dir(dir), e.Name())
				to, err := filepath.EvalSymlinks(path)
				if err != nil || named[path] || underAny(to, whole) || slices.ContainsFunc(whole, func(dir string) bool { return isUnder(dir, to) }) ||
					strings.ContainsAny(path, patternSigns) || slices.Contains(elsewhere, path) || slices.Contains(shut, path) {
					continue
				}
				named[path] = true
				out.WriteString(strconv.Quote(path) + `="read",`)
			}
		}
	}
	return out.String()
}

// codexArgs switches off each of the taker's MCP servers by name, because Codex has no flag for all of them.
// Marking the copy untrusted makes Codex ignore settings that came with the project.
// Its sandbox writes only in the copy, outside .git, and has no network. The taker's own settings may open it
// for their own work, but not for a task from someone else. A command that they always allow also stays in the
// sandbox, because Codex lets nothing out of one that closes a path. Alone, Codex asks nobody and lets nothing out.
func codexArgs(j job) ([]string, error) {
	whole, shut, open, err := fence(userHome(), j)
	if err != nil {
		return nil, err
	}
	work := j.work
	if strings.ContainsAny(work, patternSigns) {
		return nil, sorryf("herdctrl cannot shut Codex in, because %s has one of %s in its name. Use --with claude", work, patternSigns)
	}
	// Codex keeps these three from being written. On Linux it runs no command at all when one is a link. Elsewhere it could open
	// what the link leads to, and the task may have made it in an earlier run.
	for _, name := range []string{".git", ".codex", ".agents"} {
		path := filepath.Join(work, name)
		if at, err := os.Lstat(path); err != nil || at.Mode()&fs.ModeSymlink == 0 {
			continue
		}
		if to, err := filepath.EvalSymlinks(path); err != nil || runtime.GOOS == "linux" || !isUnder(to, work) {
			return nil, sorryf("Codex cannot work in this copy, because %s is a link there. Use --with claude", name)
		}
	}
	usual, rules := []string{"-c", `permissions.herdctrl.extends=":workspace"`}, ""
	if runtime.GOOS == "linux" {
		// What lies in a temporary folder is closed by name, because those folders are open.
		temp := temporary()
		shut = append(shut, slices.DeleteFunc(slices.Clone(whole), func(dir string) bool { return !underAny(dir, temp) })...)
		usual, rules = nil, around(whole, work, shut)
	} else {
		shut = append(shut, whole...)
	}
	if len(whole) > 0 {
		for _, path := range open {
			if path != work && !strings.ContainsAny(path, patternSigns) {
				rules += strconv.Quote(path) + `="read",`
			}
		}
		rules += strconv.Quote(work) + `="write",` + strconv.Quote(filepath.Join(work, ".git")) + `="read",`
	}
	for _, path := range denied(shut) {
		rules += strconv.Quote(path) + `="deny",`
	}
	first, ask := []string{"--no-daemon"}, []string{"--ask-for-approval", "on-request", "-c", `approvals_reviewer="user"`}
	if j.alone {
		first, ask = []string{"exec", "--json"}, []string{"-c", `approval_policy="never"`}
	}
	args := slices.Concat(first, ask, []string{"--disable", "hooks", "--disable", "plugins", "--disable", "apps",
		"--disable", "shell_snapshot", // Codex keeps that in its own folder, which is closed to its commands, so each would fail.
		"-c", `default_permissions="herdctrl"`}, usual, []string{"-c", "permissions.herdctrl.network.enabled=false", "-c", "permissions.herdctrl.filesystem={" + strings.TrimSuffix(rules, ",") + "}",
		"-c", "shell_environment_policy.ignore_default_excludes=false",
		"-c", "projects={" + strconv.Quote(work) + `={trust_level="untrusted"}}`})
	config, err := os.ReadFile(filepath.Join(planFolder(cmp.Or(j.plan, "codex")), "config.toml"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	seen := map[string]bool{}
	for line := range strings.Lines(string(config)) {
		code, _, _ := strings.Cut(line, "#")
		m := codexServer.FindStringSubmatch(code)
		if m == nil && strings.Contains(code, "mcp_servers") {
			return nil, sorry("herdctrl can't tell which MCP servers your Codex settings start. Use --with claude")
		}
		if m != nil && !seen[m[1]] {
			seen[m[1]] = true
			args = append(args, "-c", "mcp_servers."+m[1]+".enabled=false")
		}
	}
	return args, nil
}
