package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// back shows a result and asks. A yes that comes later, as from my agent, says with accepted which one it is about.
func (a *app) back(id, accepted string) error {
	r, err := a.checkout(".")
	if err != nil {
		return err
	}
	all, silent := a.gather(r, true)
	if silent != nil && len(all) == 0 {
		return silent
	}
	if has, _ := a.whoIsWho(false); id == "" && has.several() { // The files of the others are on the computer that sent them.
		all = slices.DeleteFunc(all, func(p parcel) bool { _, err := a.handoff(p.ID); return err != nil })
	}
	for _, p := range all {
		if p.back == nil && (id == "" || id == p.ID) {
			fmt.Printf("Waiting for %s: %s  %s\n", p.person.Name, p.ID, clean(p.Title))
			if said := p.progress(time.Now()); said != "" {
				fmt.Println(said)
			}
			if p.saved != nil && id == "" {
				fmt.Printf("To see what is done, and take the task back with it: herdctrl back %s\n", p.ID)
			}
			if p.rawBack != nil {
				fmt.Printf("There is a result in that box that %s did not seal. It was ignored.\n", p.person.Name)
			}
		}
	}
	if waiting := slices.ContainsFunc(all, func(p parcel) bool { return p.ID == id }); id != "" && !waiting {
		if h, err := a.handoff(id); err == nil && (h.State == "applied" || h.State == "closed") {
			fmt.Println("This result is already applied.")
			return nil
		}
	}
	p, err := choose(all, id, "bring back", func(p parcel) bool { return p.back != nil })
	if p == nil {
		return err
	}
	done, box := p.done()
	if done == nil {
		return nil
	}
	if err := a.letsIn(*p, true); err != nil {
		return err
	}
	doubt := a.doubt(*p)
	question, does := "Change these files in your checkout?", "changes these files in your checkout"
	if doubt != "" {
		question, does = "Put this on a branch?", "puts this on a branch"
	}
	if p.back == nil {
		question = "Take the task back with this? That ends it for " + p.person.Name + ", stops their agent and " + does + "."
	}
	fmt.Printf("# %s\n\nFrom %s, %s\n\n%s", clean(p.Title), p.person.Name, when(done.Sent), done.text())
	files, err := r.touched(done.Patch)
	if err != nil {
		return err
	}
	fmt.Printf("## Lines added and removed\n\n%s\n", clean(strings.Join(files, "\n")))
	if risky := r.runsCode(done.Patch, files); len(risky) > 0 {
		fmt.Printf("\nThese files can make your computer run programs, so the result goes on a branch and your files stay as they are:\n%s\n", bullets(risky))
	}
	if doubt != "" {
		fmt.Printf("\n%s Your files stay as they are.\n", doubt)
	}
	now := seen(box, doubt)
	how := fmt.Sprintf("After a yes to exactly this, run: herdctrl back %s --accepted %s", p.ID, now)
	switch {
	case accepted == now:
	case accepted != "":
		return sorry("nothing changed, because something newer has arrived since that yes. It is above, so look at it and ask again. " + how)
	case a.yes:
		return sorry("nothing changed, because --yes does not say to which result. The one that is here now is above. " + how)
	case !a.ask(question, done.Patch):
		fmt.Println("Nothing changed. " + how)
		return nil
	}
	said, err := a.takeBack(r, p)
	if err == nil {
		fmt.Println("\n" + said)
	}
	return err
}

// doubt is what I have to know before I take something from a person who is on hold. Whoever has their old computer could have
// made it. The person could too, before they changed, and once we connect again nothing opens it. So I may have it on a branch.
func (a *app) doubt(p parcel) string {
	i := slices.IndexFunc(a.people, func(o Person) bool { return o.Key == p.person.Key })
	if i < 0 || !a.held(a.people[i]) {
		return ""
	}
	has, until := "has", "connect with them again"
	if a.people[i].Held == "" {
		has, until = "may have", "say that they have a new one"
	}
	return fmt.Sprintf("This came from a computer that %s %s replaced. Ask them whether it is theirs. Once you %s, it can't be opened any more.", a.people[i].Name, has, until)
}

// seen names what I looked at: the box, and the doubt that was shown with it.
func seen(box []byte, doubt string) string { return digest(slices.Concat(box, []byte(doubt))) }

// letsIn says why this may not come in. Without a look by me, it does only while its task is open and its sender still works
// with me there and is not on hold.
func (a *app) letsIn(p parcel, seen bool) error {
	i := slices.IndexFunc(a.people, func(o Person) bool { return o.Key == p.person.Key })
	if i < 0 || len(a.peers[p.person.Key].Secrets) == 0 {
		return sorryf("you and %s are no longer connected, so nothing from them comes in", p.person.Name)
	}
	if h, err := a.handoff(p.ID); !seen && (a.held(a.people[i]) || err != nil || !h.open() || !a.worksWith(a.people[i], p.project)) {
		return sorry("this waits until you look at it")
	}
	return nil
}

// bring puts a result into the checkout, or on a branch when the files have changed since they were sent.
// Its box goes only after its result is in the files.
func (a *app) bring(r repo, p parcel) (said string, err error) {
	h, err := a.handoff(p.ID)
	if err != nil {
		h = Handoff{ID: p.ID, Project: r.top, Title: p.Title, To: p.To, Sent: p.Sent}
	}
	h.Line = p.by.cloud()
	h.Note, h.Tip, h.Doubt = p.back.text(), p.tip, a.doubt(p)
	if !r.applied(p) {
		if err := r.needBase(p.Base); err != nil {
			return "", err
		}
		edited, finished, err := r.compare(p)
		if err != nil {
			return "", err
		}
		files, err := r.touched(p.back.Patch)
		if err != nil {
			return "", err
		}
		problem := ""
		if h.Risky = r.runsCode(p.back.Patch, files); h.Doubt != "" {
			problem = "it may come from a computer that " + p.person.Name + " no longer uses. Ask them whether it is theirs before you use it."
		} else if len(h.Risky) > 0 {
			problem = "the result changes files that can make your computer run programs. Read them before you use them:\n" + bullets(h.Risky)
		} else if len(edited) > 0 && !finished {
			problem = "these are not as you sent them:\n" + bullets(edited)
		} else if !finished {
			if _, err := r.run(p.back.Patch, "apply", "--whitespace=nowarn", "-"); err != nil {
				problem = clash(err)
			}
		}
		if problem != "" {
			if said, err = r.keepAsBranch(p, problem); err != nil {
				return "", err
			}
			h.State = "kept"
			return said, a.saveHandoff(h)
		}
		if err := r.markApplied(p); err != nil {
			return "", err
		}
	}
	h.State = "applied"
	if err := a.saveHandoff(h); err != nil {
		return "", err
	}
	// This fails when a newer result just arrived, which then shows up as the next one to bring back.
	_ = p.by.drop(p.ID, p.tip)
	return "Applied to your files. Nothing is committed or staged.", nil
}

// compare lists the files the result touches that are no longer as they were sent, and says whether they
// already match the result.
func (r repo) compare(p parcel) (edited []string, finished bool, err error) {
	s, done, err := r.scratch(false)
	if err != nil {
		return nil, false, err
	}
	defer done()
	sent, err := s.apply(p.Base, p.Patch)
	if err != nil {
		return nil, false, err
	}
	after, err := s.apply(sent, p.back.Patch)
	if err != nil {
		return nil, false, err
	}
	if _, err := s.stage(""); err != nil {
		return nil, false, err
	}
	now, err := s.line("write-tree")
	if err != nil {
		return nil, false, err
	}
	result, err1 := s.between(sent, after)
	mine, err2 := s.between(sent, now)
	if err := errors.Join(err1, err2, s.noLinksOut(result)); err != nil {
		return nil, false, err
	}
	current := map[string]change{}
	for _, c := range mine {
		current[c.path] = c
	}
	finished = true
	for _, c := range result {
		have, changed := current[c.path]
		finished = finished && changed && have.newID == c.newID && have.newMode == c.newMode
		// Git does not report an ignored file, so look for one where the result adds a file.
		if changed || c.oldMode == absent && exists(filepath.Join(r.top, c.path)) {
			edited = append(edited, clean(c.path))
		}
	}
	return edited, finished, nil
}

// resultBranch is the local branch of a result that did not go into the files.
func resultBranch(id string) string { return "herdctrl-result/" + id }

// keepAsBranch changes no file. The branch holds the state as sent, then the result on top.
var clashes = regexp.MustCompile(`(?m)^error: (?:patch failed: )?(.+?)(?::[0-9]+|: (?:patch does not apply|already exists in working directory|does not exist in (?:index|working directory)|No such file or directory))$`)

// clash says which of my files do not let a result in.
func clash(err error) string {
	var files []string
	if no := (gitFailed{}); errors.As(err, &no) {
		for _, m := range clashes.FindAllStringSubmatch(no.said, -1) {
			if file := clean(m[1]); !slices.Contains(files, file) {
				files = append(files, file)
			}
		}
	}
	if len(files) == 0 {
		return inWords(err)
	}
	return "you changed the same places meanwhile:\n" + bullets(files)
}

func (r repo) keepAsBranch(p parcel, reason string) (string, error) {
	s, done, err := r.scratch(true)
	if err != nil {
		return "", err
	}
	defer done()
	sent, err := s.apply(p.Base, p.Patch)
	if err != nil {
		return "", err
	}
	after, err := s.apply(sent, p.back.Patch)
	if err != nil {
		return "", err
	}
	tip, err := s.commit(sent, "herdctrl: state as sent", p.Sent, p.Base)
	if err != nil {
		return "", err
	}
	if tip, err = s.commit(after, "herdctrl: result", p.back.Sent, tip); err != nil {
		return "", err
	}
	branch := resultBranch(p.ID)
	if old, err := r.line("rev-parse", "--verify", "--quiet", "refs/heads/"+branch); err == nil && old != tip {
		return "", sorryf("your files were not changed, and the branch %s already holds something else. Rename it and run this again", branch)
	} else if err != nil {
		if _, err := r.run(nil, "update-ref", "refs/heads/"+branch, tip, ""); err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("Your files were not changed, because %s\nThe result is on the local branch %s. See it with: git show %s",
		strings.TrimSpace(reason), branch, branch), nil
}

func (r repo) appliedFile(p parcel) (path, box string, err error) {
	path, err = r.line("rev-parse", "--path-format=absolute", "--git-path", "herdctrl/"+p.ID)
	return path, digest(p.rawBack), err
}

// digest names one box, to tell later whether it is still the same.
func digest(box []byte) string {
	sum := sha256.Sum256(box)
	return hex.EncodeToString(sum[:])
}

func (r repo) applied(p parcel) bool {
	path, box, err := r.appliedFile(p)
	if err != nil {
		return false
	}
	have, err := os.ReadFile(path)
	return err == nil && string(have) == box
}

func (r repo) markApplied(p parcel) error {
	path, box, err := r.appliedFile(p)
	if err != nil {
		return err
	}
	return writeFile(path, []byte(box))
}

// touched lists the files that a patch changes, each with the lines it adds and removes.
func (r repo) touched(patch []byte, how ...string) ([]string, error) {
	if err := unpacks(patch); err != nil {
		return nil, err
	}
	out, err := r.run(patch, slices.Concat([]string{"apply", "--numstat", "-z", "--allow-empty"}, how, []string{"-"})...)
	var files []string
	for entry := range strings.SplitSeq(string(out), "\x00") {
		if entry != "" {
			files = append(files, entry)
		}
	}
	return files, err
}

var (
	// Programs run what is in these folders and files by themselves: agents, editors, git, direnv and CI.
	runsCodeIn = []string{".claude", ".codex", ".muse", ".cursor", ".gemini", ".agents", ".agent", "_agents", "_agent", ".vscode", ".idea", ".zed", ".husky", ".githooks", ".devcontainer",
		".circleci", ".buildkite", ".github", ".gitea", ".forgejo", ".woodpecker", ".opencode", ".kiro", ".windsurf", ".roo", ".cline", ".continue", ".mise", "mise"}
	runsCodeNamed = []string{".mcp.json", ".gitattributes", ".gitmodules", ".envrc", ".gitlab-ci.yml", ".travis.yml", "azure-pipelines.yml",
		"jenkinsfile", "bitbucket-pipelines.yml", ".woodpecker.yml", ".drone.yml", "appveyor.yml", ".pre-commit-config.yaml", ".devcontainer.json", "opencode.json", "opencode.jsonc", ".aider.conf.yml",
		".npmrc", ".yarnrc", ".yarnrc.yml", ".pnpmfile.cjs", "flake.nix", "shell.nix"}
	runsCodeLike = regexp.MustCompile(`^\.?(lefthook(-local)?\.(yml|yaml|toml|json)|mise(\.[^.]+)*\.toml)$`)
	// Windows also finds .claude as CLAUDE~1, and other long names in the same way.
	shortName = regexp.MustCompile(`^[^.]{1,6}~[0-9]+(\.[^.]{0,3})?$`)
)

// steers says whether this entry of touched tells agents what to do, or git what to leave out.
func steers(entry string) bool {
	return slices.Contains([]string{"claude.md", "claude.local.md", "agents.md", "agents.override.md", "gemini.md", ".cursorrules", ".windsurfrules", ".clinerules", ".gitignore"},
		folded(path.Base(pathOf(entry))))
}

// pathOf is the file of an entry of touched. A path can hold a tab too.
func pathOf(entry string) string {
	return strings.SplitN(entry, "\t", 3)[2]
}

var (
	modeOf    = regexp.MustCompile(`(?m)^(?:(?:deleted file|new file|old|new) mode|index \S+) (.*)$`)
	ligatures = strings.NewReplacer("ﬀ", "ff", "ﬁ", "fi", "ﬂ", "fl", "ﬃ", "ffi", "ﬄ", "ffl", "ﬅ", "st", "ﬆ", "st", "ß", "ss")
)

// folded is a name as a Mac compares it, which sees .Claude and .claude as one.
func folded(name string) string {
	return strings.ToLower(strings.ToUpper(ligatures.Replace(clean(name))))
}

// plainFile says whether one file's part of a patch leaves an ordinary file, or nothing, and not a link. Git
// reads a mode in more ways than herdctrl writes it, so only the usual ones count.
func plainFile(part string) bool {
	modes := modeOf.FindAllStringSubmatch(part, -1)
	return len(modes) > 0 && !slices.ContainsFunc(modes, func(m []string) bool {
		return m[1] != "100644" && m[1] != "100755" && m[0] != "deleted file mode 120000"
	})
}

// runsCode picks from touched, the files of a patch, those that can run a program on the computer of whoever has them.
// So can a link, which may lead a program to such a file under another name. A patch can also move a file. Git then names
// only where it goes, and in reverse only where it was, so a file that would be gone without a word is picked too.
func (r repo) runsCode(patch []byte, touched []string) []string {
	parts := strings.Split("\n"+string(patch), "\ndiff --git ")[1:]
	watched, ignored := r.watched(), r.ignored(touched)
	var out, told []string
	for _, entry := range touched {
		told = append(told, pathOf(entry))
	}
	before, err := r.touched(patch, "--reverse")
	for _, entry := range before {
		if file := pathOf(entry); !slices.Contains(told, file) {
			out = append(out, clean(file))
		}
	}
	for i, file := range told {
		name := folded(file)
		if err != nil || len(parts) != len(touched) || !plainFile(parts[i]) || runsByName(name) || ignored(file) ||
			path.Base(name) == "head" || // It makes a folder a git repository, whose settings can name programs.
			slices.ContainsFunc(watched, func(w string) bool { return w == "." || name == w || strings.HasPrefix(name, w+"/") }) {
			out = append(out, clean(file))
		}
	}
	return out
}

// ignored says which of these files git ignores here. herdctrl sends none, and git status would not show them, but tools
// run what is in folders such as node_modules.
func (r repo) ignored(touched []string) func(file string) bool {
	var files []string
	for _, entry := range touched {
		files = append(files, pathOf(entry))
	}
	out, err := r.run([]byte(strings.Join(files, "\x00")), "check-ignore", "-z", "--stdin")
	var exit *exec.ExitError
	if none := errors.As(err, &exit) && exit.ExitCode() == 1; err != nil && !none {
		return func(string) bool { return true }
	}
	found := strings.Split(string(out), "\x00")
	return func(file string) bool { return slices.Contains(found, file) }
}

func runsByName(name string) bool {
	return slices.ContainsFunc(strings.Split(name, "/"), func(p string) bool {
		return slices.Contains(runsCodeIn, p) || slices.Contains(runsCodeNamed, p) || runsCodeLike.MatchString(p) || shortName.MatchString(p)
	})
}

// watched lists where in this checkout such files are under another name: behind a link, or where git's hooks are.
func (r repo) watched() []string {
	var places []string
	files, _ := r.run(nil, "ls-files", "-s", "-z")
	for entry := range strings.SplitSeq(string(files), "\x00") {
		if info, path, ok := strings.Cut(entry, "\t"); ok && strings.HasPrefix(info, "120000") && runsByName(folded(path)) {
			places = append(places, filepath.Join(r.top, path))
		}
	}
	for _, name := range slices.Concat(runsCodeIn, runsCodeNamed) { // They may be links that git does not know.
		places = append(places, filepath.Join(r.top, name))
	}
	// The last value is the one that herdctrl itself gives to git.
	if set, err := r.line("config", "--type=path", "--get-all", "core.hooksPath"); err == nil {
		if values := strings.Split(set, "\n"); len(values) > 1 {
			hooks := values[len(values)-2]
			if !filepath.IsAbs(hooks) {
				hooks = filepath.Join(r.top, hooks)
			}
			places = append(places, hooks)
		}
	}
	if common, err := r.line("rev-parse", "--path-format=absolute", "--git-common-dir"); err == nil {
		hooks := filepath.Join(common, "hooks")
		places = append(places, hooks)
		entries, _ := os.ReadDir(hooks)
		for _, e := range entries {
			places = append(places, filepath.Join(hooks, e.Name()))
		}
	}
	top, err := filepath.EvalSymlinks(r.top)
	if err != nil {
		return []string{"."}
	}
	var out []string
	for _, place := range places {
		if to, err := filepath.EvalSymlinks(place); err == nil {
			if rel, err := filepath.Rel(top, to); err == nil && filepath.IsLocal(rel) {
				out = append(out, folded(filepath.ToSlash(rel)))
			}
		}
	}
	return out
}
