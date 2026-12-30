package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestTakeOpensTheTerminalOfTheirChoice(t *testing.T) {
	t.Parallel()
	ps := people(t, "ana", "jan")
	ana, jan := ps[0], ps[1]
	opened := filepath.Join(jan.dir, "opened")
	fake := filepath.Join(jan.dir, "my-terminal")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\necho \"$1\" > '"+opened+"'\ncat \"$2\" >> '"+opened+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	jan.env = append(jan.env, "HERDCTRL_TERMINAL=", "TERMINAL="+fake)
	j := jan.app()
	j.do(order{Do: "add project", Path: jan.checkout})
	id := sent(t, ana.herdctrl("pass", "jan", "--yes"))
	seen := j.do(order{Do: "show", ID: id, Project: jan.checkout}).Seen
	says(t, j.do(order{Do: "take", ID: id, Project: jan.checkout, Seen: seen}).Said, "Opened in your terminal")
	eventually(t, "there: the command", func() bool { got, _ := os.ReadFile(opened); return strings.Contains(string(got), "--accepted") })
	says(t, readFile(t, opened), "-e\n", "cd '"+jan.checkout+"'", "'take' '"+id+"' '--accepted' '"+seen+"'")
}

// The page's key must not appear in the arguments of xdg-open, which every user can read in /proc.
func TestTheBrowserOpensThePageWithoutTheKeyInItsArguments(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HERDCTRL_HOME", filepath.Join(dir, "herdctrl"))
	got := filepath.Join(dir, "args")
	if err := os.WriteFile(filepath.Join(dir, "xdg-open"), []byte("#!/bin/sh\nprintf '%s' \"$*\" > '"+got+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	if err := openURL("http://127.0.0.1:1234/#thepagekey"); err != nil {
		t.Fatal(err)
	}
	args, _ := os.ReadFile(got)
	silent(t, string(args), "thepagekey")
	info, err := os.Stat(string(args))
	page, _ := os.ReadFile(string(args))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("opened %q: %v %v", args, info, err)
	}
	says(t, string(page), "http://127.0.0.1:1234/#thepagekey")
}

// Codex's sandbox covers a closed file on Linux only until something writes it anew, and no file that comes later. So what
// stays open has a name, and the rest of the home folder is not there. The cloud's scripts/attack.sh tries the real one.
func TestCodexNamesWhatIsOpen(t *testing.T) {
	root, err := os.MkdirTemp("/var/tmp", "herdctrl-") // Codex opens /tmp itself.
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	home, work := filepath.Join(root, "ana"), filepath.Join(root, "ana", ".herdctrl", "work", "a-1")
	for _, dir := range []string{"ana/.herdctrl/work/a-1", "ana/go/bin", "ana/Documents", "tools", "project", "data/claude", "data/shared"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(home, "Documents"), filepath.Join(root, "way-in")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(root, "data", "claude"))
	args, err := codexArgs(job{home: filepath.Join(home, ".herdctrl"), work: work, others: []string{filepath.Join(root, "project")}})
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(args, "\n")
	says(t, all, `":minimal"="read"`, `"/usr"="read"`, `"`+root+`/tools"="read"`, `"`+root+`/data/shared"="read"`, `"`+root+`/project"="deny"`, `"`+home+`/go/bin"="read"`, `"`+work+`"="write"`, `"`+work+`/.git"="read"`)
	silent(t, all, ":workspace", `"`+home+`"`, "Documents", "way-in", `"`+root+`"`, `"`+root+`/data"`, `"`+root+`/data/claude"`, `"`+root+`/project"="read"`)
	if slices.ContainsFunc(args, func(a string) bool { return strings.Contains(a, `"/"=`) }) {
		t.Errorf("the whole computer is open: %s", all)
	}
}

func TestMyFolderIsClosedToOthers(t *testing.T) {
	t.Parallel()
	ana := people(t, "ana", "jan")[0]
	home := filepath.Join(ana.dir, "herdctrl")
	if err := errors.Join(os.MkdirAll(home, 0o755), os.Chmod(home, 0o777)); err != nil {
		t.Fatal(err)
	}
	ana.herdctrl("settings")
	if info, err := os.Stat(home); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("others of this computer can open it: %v %v", info.Mode(), err)
	}
}
