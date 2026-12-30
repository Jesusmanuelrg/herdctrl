package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"herdctrl/internal/check"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// What herdctrl keeps in its folder.
const (
	addressFile  = "address" // of the page, while the app runs
	changesFile  = "changes" // is locked by whoever changes my files
	cloudFile    = "cloud.json"
	gitHubFile   = "github.json"
	joinFile     = "join.json"
	keyFile      = "key"
	runsFile     = "lock" // is locked by the app that runs
	machineFile  = "machine.json"
	openFile     = "open.html"
	overFile     = "over.json"
	peersFile    = "peers.json"
	peopleFile   = "people.json"
	plansFile    = "plans.json"
	removedFile  = "removed.json"
	restsFile    = "rests.json"
	settingsFile = "settings.json"
	sharedFile   = "shared.json"
	toldFile     = "told.json"
	troubleFile  = "trouble.json"
	detailsFile  = "details.jsonl"

	handoffsDir = "handoffs"
	ignoredDir  = "ignored"
	invitesDir  = "invites"
	lineDir     = "line"
	loansDir    = "loans"
	plansDir    = "plans"
	runDir      = "run"
	runningDir  = "running"
	takenDir    = "taken"
	tmpDir      = "tmp"
	updateDir   = "update"
	workDir     = "work"
)

// ownFiles is all that herdctrl writes in its folder, or once did.
var ownFiles = []string{addressFile, "before-*", changesFile, cloudFile, "continue", gitHubFile, handoffsDir, ignoredDir, invitesDir, joinFile, keyFile, lineDir, loansDir, runsFile, machineFile, openFile, overFile,
	peersFile, peopleFile, plansDir, plansFile, restsFile, troubleFile, detailsFile, runDir, runningDir, settingsFile, sharedFile, removedFile, takenDir, tmpDir, toldFile, updateDir, workDir, ".new-*"}

var errLocked = sorry("another herdctrl is at work here. Try again in a moment")

// lockFile opens a file that one herdctrl at a time can have, after so many more tries. Closing it lets the next one.
func lockFile(path string, tries int, pause time.Duration) (*os.File, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for ; lock(file) != nil; tries-- {
		if tries == 0 {
			file.Close()
			return nil, errLocked
		}
		time.Sleep(pause)
	}
	return file, nil
}

func record(dir, id string) string { return filepath.Join(dir, id+".json") }

func (a *app) saveSettings() error { return a.write(settingsFile, a.settings) }

func (a *app) savePeople() error { return a.write(peopleFile, a.people) }

// ownHome is herdctrl's folder, which may not be there yet.
func ownHome() (string, error) {
	if home := os.Getenv("HERDCTRL_HOME"); home != "" {
		return filepath.Abs(home)
	}
	user, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(user, ".herdctrl"), nil
}

func herdctrlHome() (string, error) {
	home, err := ownHome()
	if err != nil {
		return "", err
	}
	if err := errors.Join(os.MkdirAll(home, 0o700), secure(home)); err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(home)
}

// read leaves v as it is when the file does not exist yet.
func (a *app) read(name string, v any) error {
	data, err := os.ReadFile(filepath.Join(a.home, name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return as(check.Files, fmt.Errorf("%s: %w", name, err))
	}
	if err := json.Unmarshal(data, v); err != nil {
		return as(check.Files, damaged{name, fmt.Errorf("%s: %w", filepath.Join(a.home, name), err)})
	}
	return nil
}

func (a *app) write(name string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return as(check.Files, writeFile(filepath.Join(a.home, name), data))
}

func readAll[T any](a *app, dir string) ([]T, error) {
	files, _ := os.ReadDir(filepath.Join(a.home, dir))
	var out []T
	for _, f := range files {
		if !strings.HasSuffix(f.Name(), ".json") {
			continue
		}
		var v T
		if err := a.read(filepath.Join(dir, f.Name()), &v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

func writeFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".new-*") // mode 0600
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return !errors.Is(err, fs.ErrNotExist)
}
