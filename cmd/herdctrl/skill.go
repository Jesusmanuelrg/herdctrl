package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	own "herdctrl/skill"
)

var skill = own.Text

// skillFolders are where Claude Code and Codex look for the person's own skills. An agent that was never used here has none.
func skillFolders() (out []string) {
	for _, name := range planNames() {
		if home := planFolder(name); signsIn(name) && exists(home) {
			out = append(out, filepath.Join(home, "skills", "herdctrl"))
		}
	}
	return out
}

func hasSkill() bool {
	for _, dir := range skillFolders() {
		if exists(filepath.Join(dir, "SKILL.md")) {
			return true
		}
	}
	return false
}

// setSkill lets my agents run herdctrl when I tell them to. The skill names this program by its path, because on a Mac it
// is inside the app and not on the PATH.
func setSkill(on bool) (string, error) {
	dirs := skillFolders()
	if len(dirs) == 0 {
		return "", sorry("neither Claude Code nor Codex was ever used on this computer")
	}
	program, err := os.Executable()
	if err != nil {
		return "", err
	}
	if program = filepath.ToSlash(program); strings.Contains(program, " ") {
		program = `"` + program + `"`
	}
	for _, dir := range dirs {
		if on {
			err = writeFile(filepath.Join(dir, "SKILL.md"), []byte(strings.ReplaceAll(skill, "{{herdctrl}}", program)))
		} else {
			if err = os.Remove(filepath.Join(dir, "SKILL.md")); errors.Is(err, fs.ErrNotExist) {
				err = nil
			}
			_ = os.Remove(dir) // It stays when the person put something else there.
		}
		if err != nil {
			return "", err
		}
	}
	if on {
		return "Your agents know herdctrl from their next session on", nil
	}
	return "Your agents no longer know herdctrl", nil
}
