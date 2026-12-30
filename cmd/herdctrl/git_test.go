package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A connected person controls every field of a task, and this one once became an option of git.
func TestBaseIsNeverAnOption(t *testing.T) {
	ps := people(t, "ana", "jan")
	ana, jan := ps[0], ps[1]
	marker := filepath.Join(jan.dir, "ran")
	evil := "--upload-pack=id>" + marker + ";"
	ana.git("push", "-q", "origin", "origin/main:refs/tags/"+evil)
	jan.git("pull", "-q")

	t.Setenv("HERDCTRL_HOME", filepath.Join(ana.dir, "herdctrl"))
	a, err := load(true)
	if err != nil {
		t.Fatal(err)
	}
	to := a.people[0].Key
	task := Task{Header: Header{Kind: "task", ID: "00000000000000aa", From: a.key, To: to, Sent: time.Now()}, Title: "x", Message: "x", Base: evil}
	sealed, err := a.seal(task, to)
	if err != nil {
		t.Fatal(err)
	}
	r, err := a.checkout(ana.checkout)
	if err == nil {
		_, err = r.push(task.ID, "", map[string][]byte{"task": sealed})
	}
	if err != nil {
		t.Fatal(err)
	}
	out, _ := jan.try("take", "--yes")
	says(t, out, "Nothing to take")
	if exists(marker) {
		t.Error("the task ran a command")
	}
}

func TestLinksOutAreRefused(t *testing.T) {
	t.Parallel()
	ps := people(t, "ana", "jan")
	ana := ps[0]
	if err := errors.Join(os.Symlink("../../key", filepath.Join(ana.checkout, "notes")), os.Symlink("app.txt", filepath.Join(ana.checkout, "inside"))); err != nil {
		t.Fatal(err)
	}
	says(t, ana.herdctrl("pass", "jan", "--yes"), "notes", "a link to something outside the project", "A inside")

	s := at(ana.checkout)
	for to, out := range map[string]bool{"../x": false, "a/b": false, "./a": false, "../../x": true, "/etc/hosts": true, "up/../../../key": true, "../.GIT/config": true, `\\server\x`: true, `C:\x`: true, "a/../b": true} {
		id, err := s.run([]byte(to), "hash-object", "-w", "--stdin")
		if err != nil {
			t.Fatal(err)
		}
		if got, err := s.leaves(change{newMode: "120000", newID: strings.TrimSpace(string(id)), path: "dir/link"}); got != out || err != nil {
			t.Errorf("%s: %v %v", to, got, err)
		}
	}
}

func TestLinkInACommitIsRefused(t *testing.T) {
	t.Parallel()
	ps := people(t, "ana", "jan")
	ana, jan := ps[0], ps[1]
	if err := os.Symlink("../../key", filepath.Join(ana.checkout, "peek")); err != nil {
		t.Fatal(err)
	}
	ana.git("add", "peek")
	ana.git("commit", "-qm", "link")
	ana.git("push", "-q", "origin", "HEAD:main")
	ana.herdctrl("pass", "jan", "--yes")
	out, err := jan.try("take", "--yes")
	if err == nil {
		t.Errorf("it started:\n%s", out)
	}
	says(t, out, "peek is a link to something outside the project")
}

// A project's rules and CI are for its branches, so a task must not become one, here or on the remote.
func TestATaskIsNoBranch(t *testing.T) {
	t.Parallel()
	ps := people(t, "ana", "jan")
	ana, jan := ps[0], ps[1]
	here := func() string { return ana.git("for-each-ref") + jan.git("for-each-ref") }
	branches, before := ana.git("ls-remote", "--heads", "--tags", "origin"), here()
	id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
	jan.agentDoes(finishes)
	jan.herdctrl("take", id, "--yes")
	if now := ana.git("ls-remote", "--heads", "--tags", "origin"); now != branches || here() != before {
		t.Errorf("the remote has %s\nand the checkouts %s", now, here())
	}
}

// Git checks every object in a box, and one bad box does not hide the others.
func TestABrokenBranchIsNotTakenIn(t *testing.T) {
	t.Parallel()
	ps := people(t, "ana", "jan")
	ana, jan := ps[0], ps[1]
	tree := ana.git("write-tree")
	bad := ana.feeds("tree "+tree+"\nauthor nobody\ncommitter nobody\n\nbad\n", "hash-object", "-t", "commit", "--literally", "-w", "--stdin")
	ana.git("push", "-q", "origin", bad+":refs/herdctrl/00000000000000aa")
	says(t, jan.herdctrl("take", "--yes"), "Nothing to take") // also when it is the only one
	sent(t, ana.herdctrl("pass", "jan", "--yes"))
	says(t, jan.herdctrl("take", "--yes"), "From ana")
	if _, err := jan.exec(nil, "git", "cat-file", "-e", bad); err == nil {
		t.Error("the broken commit was taken in")
	}
}

// Anyone who can push can put someone's task under a second name.
func TestACopiedBranchDoesNotHideTheTask(t *testing.T) {
	t.Parallel()
	ps := people(t, "ana", "jan")
	ana, jan := ps[0], ps[1]
	id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
	ana.git("fetch", "-q", "origin", "refs/herdctrl/"+id)
	for _, copied := range []string{"00000000000000aa", "ffffffffffffff00"} {
		ana.git("push", "-q", "origin", "FETCH_HEAD:refs/herdctrl/"+copied)
	}
	j := jan.app()
	j.do(order{Do: "add project", Path: jan.checkout})
	for range 3 {
		if v := j.do(order{Do: "look"}); len(v.Requests) != 1 || v.Requests[0].ID != id {
			t.Fatalf("jan sees %+v", v.Requests)
		}
	}
}

// Anyone who can push may fill the remote with herdctrl branches. A look still finds the real task, and starts git
// a few times and not once for each branch, which would take minutes.
func TestJunkOnTheRemoteDoesNotStallALook(t *testing.T) {
	t.Parallel()
	ps := people(t, "ana", "jan")
	ana, jan := ps[0], ps[1]
	var junk strings.Builder
	for i := 1; i <= 1500; i++ {
		fmt.Fprintf(&junk, "blob\nmark :%d\ndata 14\njunk %08d\ncommit refs/herdctrl/%016x\ncommitter x <x@x> 0 +0000\ndata 0\nM 100644 :%d task\n", i, i, i, i)
	}
	ana.feeds(junk.String(), "fast-import", "--quiet")
	ana.git("push", "-q", "origin", "refs/herdctrl/*:refs/herdctrl/*")
	sent(t, ana.herdctrl("pass", "jan", "--yes"))
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	starts := filepath.Join(jan.dir, "starts")
	script := "#!/bin/sh\necho >> '" + starts + "'\nexec '" + git + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(filepath.Dir(jan.dir), "bin", "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	says(t, jan.herdctrl("take", "--yes"), "From ana")
	if data, _ := os.ReadFile(starts); len(data) == 0 || len(data) > 100 {
		t.Errorf("git started %d times", len(data))
	}
}
