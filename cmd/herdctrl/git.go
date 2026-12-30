package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"herdctrl/internal/check"
	"herdctrl/internal/pact"
)

const (
	absent     = "000000"
	insideRepo = "a repository inside the repository"
)

// remoteLimit is how long a remote may keep a look or a command waiting for its list.
var remoteLimit = 20 * time.Second

var (
	emptyRepo = regexp.MustCompile(`(?m)^error: '(.+)/' does not have a commit checked out$`)
	// What a task calls its base goes to git as an argument, so it must be a commit ID and never an option.
	commitID = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)
	// The repository's hooks and helpers never run because of herdctrl.
	neutral = []string{"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "core.safecrlf=false", "-c", "core.untrackedCache=false",
		"-c", "protocol.ext.allow=never", "-c", "push.recurseSubmodules=no", "-c", "push.gpgSign=false",
		"-c", "push.followTags=false", "-c", "commit.gpgSign=false", "-c", "submodule.recurse=false",
		"-c", "fetch.recurseSubmodules=false", "-c", "gc.auto=0", "-c", "maintenance.auto=false"}
	keptGitEnv = []string{"GIT_SSH", "GIT_SSH_COMMAND", "GIT_SSH_VARIANT", "GIT_ASKPASS", "GIT_CONFIG_GLOBAL",
		"GIT_CONFIG_NOSYSTEM", "GIT_TERMINAL_PROMPT", "GIT_SSL_NO_VERIFY", "GIT_SSL_CAINFO", "GIT_SSL_CAPATH", "GIT_PROXY_COMMAND", "GIT_EXEC_PATH"}
)

type repo struct {
	top         string
	index       string
	env         []string
	remote, url string // the remote that checkout chose, and its address
	limit       time.Duration
}

func cleanEnv() []string {
	return slices.DeleteFunc(os.Environ(), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return strings.HasPrefix(name, "GIT_") && !slices.Contains(keptGitEnv, name)
	})
}

func at(dir string) repo {
	return repo{top: dir, env: append(cleanEnv(), "GIT_OPTIONAL_LOCKS=0", "GIT_LFS_SKIP_SMUDGE=1", "GIT_PAGER=cat", "LANGUAGE=en",
		"GIT_AUTHOR_NAME=herdctrl", "GIT_AUTHOR_EMAIL=herdctrl@localhost",
		"GIT_COMMITTER_NAME=herdctrl", "GIT_COMMITTER_EMAIL=herdctrl@localhost")}
}

func (r repo) with(env ...string) repo {
	r.env = append(slices.Clone(r.env), env...)
	return r
}

func (r repo) run(stdin []byte, args ...string) ([]byte, error) {
	// A remote that never answers must not stop the watcher for good.
	limit := cmp.Or(r.limit, 5*time.Minute)
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append(slices.Clone(neutral), args...)...)
	cmd.WaitDelay = time.Second // Git's own ssh can outlive it and keep the output open.
	cmd.Dir, cmd.Env = r.top, r.env
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out, problem bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &problem
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, as(check.Silent, fmt.Errorf("git %s got no answer in %v (%w)", args[0], limit, ctx.Err()))
		}
		failed := gitFailed{args[0], strings.TrimSpace(problem.String()), err}
		if strings.Contains(strings.ToLower(problem.String()), "could not resolve host") { // This computer is offline.
			return nil, failed
		}
		return nil, as(check.Git, failed)
	}
	return out.Bytes(), nil
}

func (r repo) line(args ...string) (string, error) {
	out, err := r.run(nil, args...)
	return strings.TrimSpace(string(out)), err
}

// In a bare repository there are no files to work on either.
var notCheckout = regexp.MustCompile(`not a git repository|must be run in a work tree`)

// checkout is the repository around a folder, and the remote that carries the boxes.
func (a *app) checkout(dir string) (repo, error) {
	top, err := at(dir).line("rev-parse", "--show-toplevel")
	if no := (gitFailed{}); errors.As(err, &no) && notCheckout.MatchString(no.said) {
		return repo{}, sorryFor(err, "this is not a git checkout of a project")
	} else if _, gone := os.Stat(dir); err != nil && errors.Is(gone, fs.ErrNotExist) {
		return repo{}, sorryFor(err, "there is no folder with this path here. If the project moved, add it again from its new place")
	} else if err != nil {
		return repo{}, err
	}
	top = filepath.FromSlash(top) // Git for Windows answers C:/Users/…
	if rel, err := filepath.Rel(top, a.home); err == nil && filepath.IsLocal(rel) {
		return repo{}, sorry("herdctrl's own folder is inside this project. Move it somewhere else, and say where with HERDCTRL_HOME")
	}
	r := at(top)
	names, err := r.line("remote")
	if err != nil {
		return repo{}, err
	}
	remotes := strings.Fields(names)
	if slices.Contains(remotes, "origin") {
		r.remote = "origin"
	} else if len(remotes) == 1 {
		r.remote = remotes[0]
	} else {
		return repo{}, sorry("this checkout needs a remote named origin that both of you can push to")
	}
	r.url, _ = r.line("config", "--get", "remote."+r.remote+".url")
	return r, nil
}

// ownTemp makes a temporary folder inside herdctrl's own. Codex lets a teammate's task write in the system's, and git
// runs programs that the settings in its folder name.
func ownTemp() (string, error) {
	home, err := herdctrlHome()
	if err != nil {
		return "", err
	}
	all := filepath.Join(home, tmpDir)
	if err := os.MkdirAll(all, 0o700); err != nil {
		return "", err
	}
	left, _ := os.ReadDir(all)
	for _, old := range left { // from a herdctrl that was ended in the middle
		if info, err := old.Info(); err == nil && time.Since(info.ModTime()) > 24*time.Hour {
			os.RemoveAll(filepath.Join(all, old.Name()))
		}
	}
	return os.MkdirTemp(all, "git-")
}

// scratch works on a temporary index. Unless keep is set, new objects are temporary too, so a secret that is
// read and then withheld leaves no copy behind.
func (r repo) scratch(keep bool) (repo, func(), error) {
	dir, err := ownTemp()
	if err != nil {
		return repo{}, nil, err
	}
	done := func() { os.RemoveAll(dir) }
	s := r.with("GIT_INDEX_FILE=" + filepath.Join(dir, "index"))
	s.index = filepath.Join(dir, "index")
	if keep {
		return s, done, nil
	}
	objects, err := r.line("rev-parse", "--path-format=absolute", "--git-path", "objects")
	if err == nil {
		err = os.Mkdir(filepath.Join(dir, "objects"), 0o700)
	}
	if err != nil {
		done()
		return repo{}, nil, err
	}
	return s.with("GIT_OBJECT_DIRECTORY="+filepath.Join(dir, "objects"),
		"GIT_ALTERNATE_OBJECT_DIRECTORIES="+strconv.Quote(objects)), done, nil
}

// alone works on a teammate's copy with a git folder of herdctrl's own. Their agent may have written the copy's
// .git, and git runs programs that its settings name, such as a filter for every file it adds. New objects
// are temporary, as with scratch, and in a folder that their agent cannot read.
func alone(work string) (repo, func(), error) {
	dir, err := ownTemp()
	if err != nil {
		return repo{}, nil, err
	}
	done := func() { os.RemoveAll(dir) }
	if _, err := at(dir).run(nil, "init", "--quiet", "--template=", "own"); err != nil {
		done()
		return repo{}, nil, err
	}
	s := at(work).with("GIT_DIR="+filepath.Join(dir, "own", ".git"), "GIT_WORK_TREE="+work, "GIT_INDEX_FILE="+filepath.Join(dir, "index"),
		"GIT_ALTERNATE_OBJECT_DIRECTORIES="+strconv.Quote(filepath.Join(work, ".git", "objects")))
	return s, done, nil
}

// stage puts the work tree into the scratch index, starting from the checkout's own index or from a tree.
// It gives back the folders it had to leave out, which are repositories of their own without a commit.
func (s repo) stage(from string) (left []Withheld, err error) {
	args := []string{"-c", "advice.addEmbeddedRepo=false", "add", "-A", "--", ":/"}
	if from != "" {
		if _, err := s.run(nil, "read-tree", from); err != nil {
			return nil, err
		}
		// Git would look into a repository inside this one with that one's own settings, which can name a program.
		files, err := s.all(from)
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			if f.newMode == "160000" {
				args = append(args, ":(exclude,top,literal)"+f.path)
			}
		}
	} else if err := s.copyIndex(); err != nil {
		return nil, err
	}
	for {
		_, err := s.with("LC_ALL=C").run(nil, args...)
		if err == nil {
			return left, nil
		}
		m := emptyRepo.FindStringSubmatch(err.Error())
		if m == nil || slices.Contains(args, ":(exclude,top,literal)"+m[1]) {
			return nil, err
		}
		left = append(left, Withheld{clean(m[1]), insideRepo})
		args = append(args, ":(exclude,top,literal)"+m[1])
	}
}

func (s repo) copyIndex() error {
	index, err := at(s.top).line("rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return err
	}
	info, err := os.Stat(index)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(index)
	if err != nil {
		return err
	}
	if err := os.WriteFile(s.index, data, 0o600); err != nil {
		return err
	}
	// Git compares this time with each file's time to notice an edit made right after the index was written.
	return os.Chtimes(s.index, info.ModTime(), info.ModTime())
}

// again puts into the index only what the copy itself holds. Git opens a file a moment after it looked at it, and their agent
// can put a link there in between, or in place of its folder. So it is read once more, in a way that no link leads out of
// the copy. What is not there stays as it was sent, and its name is not told, because that could be private too.
func (s repo) again(sent string, left []Withheld) ([]Withheld, error) {
	root, err := os.OpenRoot(s.top)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	here := func(path string) bool { _, err := root.Lstat(path); return err == nil }
	left = slices.DeleteFunc(left, func(w Withheld) bool { return !here(w.Path) })
	tree, err := s.line("write-tree")
	if err != nil {
		return nil, err
	}
	changed, err := s.between(sent, tree)
	if err != nil {
		return nil, err
	}
	var fixes bytes.Buffer
	for _, c := range changed {
		if c.newMode == absent || c.newMode == "160000" && here(c.path) {
			continue
		}
		data, ok := readIn(root, c)
		if !ok {
			if here(c.path) {
				left = append(left, Withheld{clean(c.path), "too large, or it changed while herdctrl read it"})
			}
			fmt.Fprintf(&fixes, "%s %s\t%s\x00", c.oldMode, c.oldID, c.path)
		} else if objectID(data, len(c.newID)) != c.newID {
			id, err := s.object(c, data)
			if err != nil {
				return nil, err
			}
			fmt.Fprintf(&fixes, "%s %s\t%s\x00", c.newMode, id, c.path)
		}
	}
	if fixes.Len() > 0 {
		_, err = s.run(fixes.Bytes(), "update-index", "-z", "--index-info")
	}
	return left, err
}

// readIn reads a changed file, or where a changed link leads, without leaving the folder.
func readIn(root *os.Root, c change) ([]byte, bool) {
	if c.newMode == "120000" {
		to, err := root.Readlink(c.path)
		return []byte(to), err == nil
	}
	f, err := root.OpenFile(c.path, os.O_RDONLY|withoutWaiting, 0)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() || info.Size() > 1<<28 {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(f, 1<<28))
	return data, err == nil
}

// objectID is what git calls these bytes, in a repository whose names have this length.
func objectID(data []byte, length int) string {
	h := sha1.New()
	if length == 64 {
		h = sha256.New()
	}
	fmt.Fprintf(h, "blob %d\x00", len(data))
	h.Write(data)
	return hex.EncodeToString(h.Sum(nil))
}

// object stores these bytes as git would store the file, for example with other line endings.
func (s repo) object(c change, data []byte) (string, error) {
	args := []string{"hash-object", "-w", "--stdin"}
	if c.newMode != "120000" {
		args = append(args, "--path="+c.path)
	}
	out, err := s.run(data, args...)
	return strings.TrimSpace(string(out)), err
}

type change struct{ oldMode, newMode, oldID, newID, status, path string }

func changes(raw []byte) []change {
	var out []change
	parts := strings.Split(string(raw), "\x00")
	for i := 0; i+1 < len(parts); i += 2 {
		f := strings.Fields(strings.TrimPrefix(parts[i], ":"))
		out = append(out, change{f[0], f[1], f[2], f[3], f[4], parts[i+1]})
	}
	return out
}

func (r repo) between(from, to string) ([]change, error) {
	raw, err := r.run(nil, "diff-tree", "-r", "--raw", "-z", "--no-renames", "--no-abbrev", "--ignore-submodules=none", from, to)
	return changes(raw), err
}

// pack turns the staged state into a patch against a tree, leaving out every file that may not be sent.
func (s repo) pack(against string, include, mine []string) (patch []byte, files []string, withheld []Withheld, err error) {
	tree, err := s.line("write-tree")
	if err != nil {
		return nil, nil, nil, err
	}
	changed, err := s.between(against, tree)
	if err != nil {
		return nil, nil, nil, err
	}
	for _, path := range include {
		if !slices.ContainsFunc(changed, func(c change) bool { return c.path == path }) {
			return nil, nil, nil, sorryf("--include %s: no changed file has that path. Give it from the top of the project", path)
		}
	}
	var ids []string
	for _, c := range changed {
		ids = append(ids, c.newID)
	}
	sizes, err := s.known(ids)
	if err != nil {
		return nil, nil, nil, err
	}
	var undo bytes.Buffer
	for _, c := range changed {
		own := c.path == ".herdctrl" || strings.HasPrefix(c.path, ".herdctrl/")
		reason := ""
		if !own && c.newMode != absent {
			if reason, err = s.refused(c, sizes, slices.Contains(include, c.path), mine); err != nil {
				return nil, nil, nil, err
			}
		}
		if own || reason != "" {
			fmt.Fprintf(&undo, "%s %s\t%s\x00", c.oldMode, c.oldID, c.path)
		} else {
			files = append(files, c.status+" "+clean(c.path))
		}
		if reason != "" {
			withheld = append(withheld, Withheld{clean(c.path), reason})
		}
	}
	if undo.Len() > 0 {
		if _, err = s.run(undo.Bytes(), "update-index", "-z", "--index-info"); err != nil {
			return nil, nil, nil, err
		}
		if tree, err = s.line("write-tree"); err != nil {
			return nil, nil, nil, err
		}
	}
	patch, err = s.run(nil, "diff-tree", "-r", "-p", "-U3", "--binary", "--full-index", "--no-renames", "--no-ext-diff",
		"--no-textconv", "--no-color", "--src-prefix=a/", "--dst-prefix=b/", against, tree)
	if err == nil {
		err = unpacks(patch)
	}
	return patch, files, withheld, err
}

func (s repo) refused(c change, sizes map[string]int, included bool, mine []string) (string, error) {
	if c.newMode == "160000" {
		return insideRepo, nil
	}
	if out, err := s.leaves(c); out || err != nil {
		return "a link to something outside the project", err
	}
	if !included {
		if reason := refusedName(c.path); reason != "" {
			return reason, nil
		}
		if sizes[c.newID] > tooLarge {
			return "larger than 5 MB", nil
		}
	}
	data, err := s.run(nil, "cat-file", "blob", c.newID)
	if err != nil {
		return "", err
	}
	if holdsMine(string(data), mine) {
		return "holds your herdctrl key or the secret of an invitation", nil
	}
	if included {
		return "", nil
	}
	return refusedContent(c.path, data), nil
}

// leaves says whether a change is a link that may point out of the project. An agent would read through it.
// ".." counts only at the start of a link, where the folders above are real. After a name it could follow
// another link first. So when no link leaves by itself, no chain of them does.
func (r repo) leaves(c change) (bool, error) {
	if c.newMode != "120000" {
		return false, nil
	}
	data, err := r.run(nil, "cat-file", "blob", c.newID)
	to := string(data)
	if strings.HasPrefix(to, "/") || strings.Contains(to, `\`) { // Windows takes both for a way out.
		return true, err
	}
	named := false
	for part := range strings.SplitSeq(to, "/") {
		if part == ".." && named || strings.EqualFold(part, ".git") {
			return true, err
		}
		named = named || part != ".." && part != "." && part != ""
	}
	return filepath.IsAbs(to) || !filepath.IsLocal(filepath.Join(filepath.Dir(c.path), to)), err
}

// noLinksOut refuses what another person sent when it holds such a link. herdctrl never packs one.
func (r repo) noLinksOut(list []change) error {
	var problems []error
	for _, c := range list {
		out, err := r.leaves(c)
		if out {
			err = errors.Join(err, sorryf("refused, because %s is a link to something outside the project", clean(c.path)))
		}
		problems = append(problems, err)
	}
	return errors.Join(problems...)
}

func (r repo) all(tree string) ([]change, error) {
	raw, err := r.run(nil, "ls-tree", "-r", "-z", tree)
	var out []change
	for entry := range strings.SplitSeq(string(raw), "\x00") {
		if info, path, ok := strings.Cut(entry, "\t"); ok {
			f := strings.Fields(info)
			out = append(out, change{newMode: f[0], newID: f[2], path: path})
		}
	}
	return out, err
}

// known gives the size of each object this repository has.
func (r repo) known(ids []string) (map[string]int, error) {
	if len(ids) == 0 {
		return map[string]int{}, nil
	}
	out, err := r.run([]byte(strings.Join(ids, "\n")+"\n"), "cat-file", "--batch-check=%(objectname) %(objectsize)")
	sizes := map[string]int{}
	for line := range strings.Lines(string(out)) {
		id, size, _ := strings.Cut(strings.TrimSpace(line), " ")
		if n, err := strconv.Atoi(size); err == nil {
			sizes[id] = n
		}
	}
	return sizes, err
}

func (s repo) apply(tree string, patch []byte) (string, error) {
	if err := unpacks(patch); err != nil {
		return "", err
	}
	if _, err := s.run(nil, "read-tree", tree); err != nil {
		return "", err
	}
	if len(patch) > 0 {
		if _, err := s.run(patch, "apply", "--cached", "--whitespace=nowarn", "-"); err != nil {
			return "", err
		}
	}
	return s.line("write-tree")
}

func (r repo) commit(tree, message string, sent time.Time, parents ...string) (string, error) {
	args := []string{"commit-tree", tree, "-m", message}
	for _, p := range parents {
		args = append(args, "-p", p)
	}
	date := fmt.Sprintf("%d +0000", sent.Unix())
	return r.with("GIT_AUTHOR_DATE="+date, "GIT_COMMITTER_DATE="+date).line(args...)
}

// The boxes are outside the branches, so the rules and the CI that a project has for its branches do not see them. The name of
// one is the ID of its task, or ask-<id> for an invitation to a GitHub account, key-<id> for one by link, and join-<id> for the
// answer to either.
const boxRefs, branchRefs = "refs/herdctrl/", "refs/heads/"

// branches lists the project's own ones on the remote. An older herdctrl had its boxes among them.
func (r repo) branches() (map[string]string, error) {
	r.limit = remoteLimit
	out, err := r.run(nil, "ls-remote", "--heads", r.remote)
	heads := refs(out, branchRefs)
	maps.DeleteFunc(heads, func(name, _ string) bool { return strings.HasPrefix(name, "herdctrl/") })
	return heads, err
}

// answers says whether the remote answers soon, for someone who waits. Bringing in large boxes may then take longer.
func (r repo) answers() error {
	r.limit = remoteLimit
	_, err := r.run(nil, "ls-remote", r.remote, boxRefs+"*")
	return err
}

func refs(listed []byte, under string) map[string]string {
	found := map[string]string{}
	for line := range strings.Lines(string(listed)) {
		if id, ref, ok := strings.Cut(strings.TrimSpace(line), "\t"); ok && strings.HasPrefix(ref, under) {
			found[strings.TrimPrefix(ref, under)] = id
		}
	}
	return found
}

// boxes lists the boxes on the remote and brings them in. Git lists only branches and tags by themselves, and a large
// project has a ref for each pull request. So this fetches the boxes as the refs of a worktree that lasts as long as the
// call, which asks the remote for nothing else and leaves no ref here.
func (r repo) boxes(limit time.Duration) (map[string]string, error) {
	r.limit = limit
	common, err := r.line("rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return nil, err
	}
	dir, err := ownTemp()
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	if err := errors.Join(os.WriteFile(filepath.Join(dir, "HEAD"), []byte("ref: refs/heads/none\n"), 0o600),
		os.WriteFile(filepath.Join(dir, "commondir"), []byte(common+"\n"), 0o600)); err != nil {
		return nil, err
	}
	const here = "refs/worktree/herdctrl/"
	w := r.with("GIT_DIR=" + dir)
	_, err = w.run(nil, "-c", "fetch.fsckObjects=true", "fetch", "--quiet", "--no-tags", "--no-prune", "--no-write-fetch-head", "--refmap=",
		r.remote, "+"+boxRefs+"*:"+here+"*")
	var out []byte
	under := here
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return nil, err
	case err != nil: // One broken box stops them all, so list them, and let fetch take them one by one.
		under = boxRefs
		out, err = r.run(nil, "ls-remote", r.remote, boxRefs+"*")
	default:
		out, err = w.run(nil, "for-each-ref", "--format=%(objectname)%09%(refname)", here)
	}
	if err != nil {
		return nil, err
	}
	return refs(out, under), nil
}

// broken remembers the boxes that git would not take in, so that one of them does not stop the
// others, look after look.
var broken sync.Map

func (r repo) missing(heads map[string]string) (names []string, err error) {
	have, err := r.known(slices.Collect(maps.Values(heads)))
	for name, id := range heads {
		if _, ok := have[id]; !ok {
			names = append(names, name)
		}
	}
	return names, err
}

// fetch brings in what these refs lead to, without creating or moving any ref here.
func (r repo) fetch(refs []string, check bool) error {
	r = r.with("LC_ALL=C", "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=fetch.fsckObjects", "GIT_CONFIG_VALUE_0="+strconv.FormatBool(check))
	_, err := r.run([]byte(strings.Join(refs, "\n")+"\n"), "fetch", "--quiet", "--no-tags", "--no-prune", "--no-write-fetch-head",
		"--refmap=", "--stdin", r.remote)
	return err
}

// fetchBranches checks nothing, because the project's own history may hold an old object that the check refuses, and that
// git took in already.
func (r repo) fetchBranches(heads map[string]string) error {
	names, err := r.missing(heads)
	if err != nil || len(names) == 0 {
		return err
	}
	for i, name := range names {
		names[i] = branchRefs + name
	}
	return r.fetch(names, false)
}

// fetchBoxes brings in the boxes that are not here yet. Anyone who can push makes them, so git checks every object in them.
func (r repo) fetchBoxes(boxes map[string]string) error {
	boxes = maps.Clone(boxes)
	maps.DeleteFunc(boxes, func(_, id string) bool { _, bad := broken.Load(id); return bad })
	names, err := r.missing(boxes)
	if err != nil || len(names) == 0 {
		return err
	}
	var refs []string
	for _, name := range names {
		refs = append(refs, boxRefs+name)
	}
	if err = r.fetch(refs, true); err == nil {
		return nil
	}
	var failed []string
	answers := false
	for i, ref := range refs {
		id := boxes[names[i]]
		if one := r.fetch([]string{ref}, true); one == nil {
			answers = true
		} else if strings.Contains(one.Error(), "fsck error") {
			broken.Store(id, true)
		} else {
			failed = append(failed, id)
		}
	}
	// When none comes, the remote may be the problem, and those are tried again next time.
	if len(failed) > 0 && !answers {
		return err
	}
	for _, id := range failed {
		broken.Store(id, true)
	}
	return nil
}

// base is the newest commit of the current branch that is already on the remote.
func (r repo) base() (string, error) {
	heads, err := r.branches()
	if err != nil {
		return "", err
	}
	shared := func() (string, error) {
		have, err := r.known(slices.Collect(maps.Values(heads)))
		if err != nil || len(have) == 0 {
			return "", errors.Join(err, sorry("no branch of the remote is here"))
		}
		return r.line(append([]string{"merge-base", "HEAD"}, slices.Collect(maps.Keys(have))...)...)
	}
	// The branches that are already here are usually enough, and a large project has many others.
	if base, err := shared(); err == nil {
		return base, nil
	}
	if err := r.fetchBranches(heads); err != nil {
		return "", err
	}
	base, err := shared()
	if err != nil {
		return "", sorry("the remote has no commit of this branch yet. Push a branch first")
	}
	return base, nil
}

func (r repo) needBase(base string) error {
	have, err := r.known([]string{base})
	if err != nil || len(have) > 0 {
		return err
	}
	heads, err := r.branches()
	if err == nil {
		err = r.fetchBranches(heads)
	}
	if err == nil {
		have, err = r.known([]string{base})
	}
	if err == nil && len(have) == 0 {
		return sorry("the commit this task started from is no longer on the remote")
	}
	return err
}

// read is how a remote gives files. It brings in the boxes that are not here yet.
func (r repo) read(versions map[string]string, kinds []string, use func(name, kind string, data []byte)) error {
	if err := r.fetchBoxes(versions); err != nil {
		return err
	}
	names := map[string][]string{} // by file, because anyone can put a box under another ID too
	for name, tip := range versions {
		for _, kind := range kinds {
			names[tip+":"+kind] = append(names[tip+":"+kind], name)
		}
	}
	return r.blobs(slices.Collect(maps.Keys(names)), pact.MostFile, func(file string, data []byte) {
		_, kind, _ := strings.Cut(file, ":")
		for _, name := range names[file] {
			use(name, kind, data)
		}
	})
}

func (r repo) now(id string) (cargo, error) {
	found, err := r.boxes(remoteLimit)
	tip := found[id]
	if err != nil || tip == "" {
		return cargo{by: r}, err
	}
	if have, err := r.known([]string{tip}); err != nil || len(have) == 0 {
		return cargo{by: r}, errors.Join(err, sorry("this task changed just now, and the new state did not arrive yet. Try again"))
	}
	return cargo{by: r, versions: map[string]string{id: tip}}, nil
}

// change pushes the whole box, because a commit holds all of it.
func (r repo) change(p *parcel, do string, files map[string][]byte) (tip string, err error) {
	all, had := map[string][]byte{}, p.files()
	for _, kind := range keeps[do] {
		if had[kind] != nil {
			all[kind] = had[kind]
		}
	}
	maps.Copy(all, p.brings(do, files))
	return r.push(p.ID, p.tip, all)
}

func (r repo) cloud() bool { return false }

func (r repo) within(limit time.Duration) carrier {
	r = r.with("GIT_TERMINAL_PROMPT=0", "SSH_ASKPASS_REQUIRE=force", "SSH_ASKPASS=false")
	r.limit = limit
	return r
}

// blobs gives each of these files, named as commit:path, to use. A missing file or one over limit is left out.
// It holds at most about as much as the largest box at once, because anyone who can push can make many.
func (r repo) blobs(specs []string, limit int, use func(spec string, data []byte)) error {
	if len(specs) == 0 {
		return nil
	}
	sizes, err := r.run([]byte(strings.Join(specs, "\n")+"\n"), "cat-file", "--batch-check=%(objectsize)")
	if err != nil {
		return err
	}
	var batch []string
	held := 0
	read := func() error {
		if len(batch) == 0 {
			return nil
		}
		data, err := r.run([]byte(strings.Join(batch, "\n")+"\n"), "cat-file", "--batch=%(objectsize)")
		for _, spec := range batch {
			head, rest, ok := bytes.Cut(data, []byte("\n"))
			n, bad := strconv.Atoi(string(head))
			if !ok || bad != nil || n+1 > len(rest) {
				return errors.Join(err, sorry("git gave an answer that herdctrl can't read. Update git, and try again"))
			}
			use(spec, bytes.Clone(rest[:n]))
			data = rest[n+1:]
		}
		batch, held = nil, 0
		return err
	}
	lines := strings.Split(string(sizes), "\n")
	for i, spec := range specs {
		n, err := strconv.Atoi(lines[i])
		if err != nil || n > limit {
			continue
		}
		if held+n > pact.MostFile {
			if err := read(); err != nil {
				return err
			}
		}
		batch, held = append(batch, spec), held+n
	}
	return read()
}

// push puts files in a box. Without a parent the box must not exist yet. It fails when the box has changed since parent, so two
// people can never both change a task.
func (r repo) push(name, parent string, files map[string][]byte) (tip string, err error) {
	// A later push builds on this commit, so only the first one, from the sender, leaves nothing behind.
	s, done, err := r.scratch(parent != "")
	if err != nil {
		return "", err
	}
	defer done()
	var tree bytes.Buffer
	for name, data := range files {
		if err := maySend(data); err != nil {
			return "", err
		}
		blob, err := s.run(data, "hash-object", "-w", "--stdin")
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&tree, "100644 blob %s\t%s\n", bytes.TrimSpace(blob), name)
	}
	made, err := s.run(tree.Bytes(), "mktree")
	if err != nil {
		return "", err
	}
	var parents []string
	if parent != "" {
		parents = []string{parent}
	}
	commit, err := s.commit(string(bytes.TrimSpace(made)), "herdctrl", time.Now(), parents...)
	if err != nil {
		return "", err
	}
	// Pushing to a named remote would also leave a tracking ref here.
	url, err := r.line("remote", "get-url", "--push", r.remote)
	if err != nil {
		return "", err
	}
	ref := boxRefs + name
	_, err = s.run(nil, "push", "--quiet", "--force-with-lease="+ref+":"+parent, url, commit+":"+ref)
	return commit, err
}

// drop deletes a box that is still at tip. One that is gone already, such as through another checkout of the
// same project, is fine.
func (r repo) drop(id, tip string) error {
	url, err := r.line("remote", "get-url", "--push", r.remote)
	if err != nil {
		return err
	}
	ref := boxRefs + id
	if _, err = r.run(nil, "push", "--quiet", "--force-with-lease="+ref+":"+tip, url, ":"+ref); err != nil {
		if boxes, silent := r.boxes(remoteLimit); silent == nil && boxes[id] == "" {
			return nil
		}
	}
	return err
}
