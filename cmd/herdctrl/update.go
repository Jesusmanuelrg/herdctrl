package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"herdctrl/internal/pact"
)

// herdctrl gets its new versions from the site that it was downloaded from. The site is not trusted with them: it hands out
// a list of the files of the newest version, signed with a key that it does not have.

// updateKey is the public half of that key. scripts/site.sh sets it for the downloads of a site. One that a person built
// has none and stays as it is.
var updateKey = ""

const (
	updateLargest = 200 << 20
	updatedExit   = 75               // tells the Mac app to start again, from the version that is now in its place
	unseenFor     = 10 * time.Minute // since someone last had the page open, so that a sign-in in the browser has time
)

// Update is a newer version. ByHand means that herdctrl could not put it in place here.
type Update struct {
	Version string
	ByHand  bool `json:",omitempty"`
}

// newer never lets an old version pass for a new one, also when it is signed.
func newer(version, than string) bool {
	a, b := pact.VersionName.FindStringSubmatch(version), pact.VersionName.FindStringSubmatch(than)
	if a == nil || b == nil {
		return false
	}
	for i := 1; i < len(a); i++ {
		x, _ := strconv.Atoi(a[i])
		y, _ := strconv.Atoi(b[i])
		if x != y {
			return x > y
		}
	}
	return false
}

func updateFile(version string) string {
	switch runtime.GOOS {
	case "darwin":
		return "herdctrl-" + version + ".dmg"
	case "windows":
		return "herdctrl-" + version + "-windows-" + runtime.GOARCH + ".zip"
	}
	return "herdctrl-" + version + "-linux-" + runtime.GOARCH + ".tar.gz"
}

func fetch(ctx context.Context, name string, to io.Writer, most int64) error {
	q, err := http.NewRequestWithContext(ctx, "GET", cloudAt()+"/update/"+name, nil)
	if err != nil {
		return err
	}
	r, err := http.DefaultClient.Do(q)
	if err != nil {
		return err
	}
	defer r.Body.Close()
	if r.StatusCode != http.StatusOK {
		return refusal{status: r.StatusCode}
	}
	n, err := io.Copy(to, io.LimitReader(r.Body, most+1))
	if err == nil && n > most {
		err = sorry("the new version is too large")
	}
	return err
}

// newVersion looks for a newer version and makes it ready beside the one that runs. It gives nil when there is none, and what
// it had when that is still the newest.
func newVersion(home string, had *Update) (*Update, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	var list bytes.Buffer
	if err := fetch(ctx, "latest", &list, 1<<16); err != nil {
		return nil, err
	}
	r, err := pact.ReadRelease(list.Bytes(), set("HERDCTRL_UPDATE_KEY", updateKey))
	if err != nil || !newer(r.Version, version) {
		return nil, err
	}
	// One key signs for every site of ours, so a site could hand out what is for another one, such as the one for testing.
	if r.Sums["site"] != cloudAt() {
		return nil, sorry("the new version is for another site")
	}
	if had != nil && !had.ByHand && had.Version == r.Version {
		return had, nil
	}
	u := &Update{Version: r.Version, ByHand: true}
	place, err := installedAt()
	if err != nil {
		return u, err
	}
	name := updateFile(r.Version)
	file := filepath.Join(home, updateDir, name)
	if sum, err := sumOf(file); err != nil || sum != r.Sums[name] {
		if err := errors.Join(os.RemoveAll(filepath.Dir(file)), os.MkdirAll(filepath.Dir(file), 0o700)); err != nil {
			return u, err
		}
		to, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return u, err
		}
		if err := errors.Join(fetch(ctx, name, to, updateLargest), to.Close()); err != nil {
			return nil, err // Next time, maybe.
		}
		if sum, err := sumOf(file); err != nil || sum != r.Sums[name] {
			return nil, errors.Join(sorry("the new version is not the signed one"), err, os.Remove(file))
		}
	}
	// It must be on the same disk as the old one, to take its place in one step.
	next := nextTo(place, r.Version)
	if err := errors.Join(os.RemoveAll(next), unpack(ctx, file, next)); err != nil {
		return u, errors.Join(err, os.RemoveAll(next))
	}
	said, err := exec.CommandContext(ctx, programOf(next), "version").Output()
	if err != nil || strings.TrimSpace(string(said)) != "herdctrl "+r.Version {
		return u, errors.Join(sorry("the new version does not run here"), err, os.RemoveAll(next))
	}
	u.ByHand = false
	return u, os.RemoveAll(filepath.Dir(file))
}

func sumOf(path string) (string, error) {
	data, err := os.ReadFile(path)
	return digest(data), err
}

// newMark begins the name of a new version that waits beside the one that is installed. app/place.swift
// begins its own with it.
const newMark = ".herdctrl-new"

// nextTo is where a new version waits, beside the one that is installed. Each herdctrl and each version has a place of its own,
// so one that is ready goes in whole while another is unpacked.
func nextTo(place, version string) string {
	return filepath.Join(filepath.Dir(place), fmt.Sprintf(newMark+"-%d-%s%s", os.Getpid(), version, filepath.Ext(place)))
}

func cleanUp(home, place string) {
	cleanSystem(home, place)
	left, _ := filepath.Glob(filepath.Join(filepath.Dir(place), newMark+"*"))
	for _, path := range left {
		_ = os.RemoveAll(path)
	}
}

// updates says whether this herdctrl can get new versions.
func updates() bool { return set("HERDCTRL_UPDATE_KEY", updateKey) != "" && cloudAt() != "" }

// keepNew looks for new versions as long as herdctrl runs, and puts one in place when nobody would notice.
func (s *server) keepNew() {
	if !updates() {
		return
	}
	pause := every("HERDCTRL_UPDATE_EVERY", 4*time.Hour)
	if place, err := installedAt(); err == nil {
		cleanUp(s.home, place)
	}
	for due := time.Now().Add(min(pause, time.Minute)); ; time.Sleep(min(pause, 5*time.Second)) {
		if time.Now().After(due) {
			u, err := newVersion(s.home, s.newest())
			if u != nil || err == nil {
				s.showing.Lock()
				s.update = u
				s.showing.Unlock()
			}
			if err != nil {
				fmt.Fprintln(os.Stderr, "herdctrl:", explain(s.home, err))
			}
			due = time.Now().Add(pause)
		}
		if s.unnoticed() && s.renew(false) == nil {
			s.leave()
		}
		if s.renewed.Load() {
			return
		}
	}
}

func (s *server) newest() *Update {
	s.showing.Lock()
	defer s.showing.Unlock()
	return s.update
}

// unnoticed says whether the new version may go in now: I did not ask to be asked, nobody looks at the page, and nothing
// runs that would have to start again. A sign-in that ended or that I left is no reason to wait, and neither is a look that
// fails, because the new version may be what mends it.
func (s *server) unnoticed() bool {
	s.showing.Lock()
	quiet := s.update != nil && !s.update.ByHand && time.Since(s.seen) > every("HERDCTRL_UNSEEN_FOR", unseenFor) && !s.running.Load() &&
		(s.adding == nil || s.adding.State != "waiting") && (s.signing == nil || time.Now().After(s.signing.until))
	s.showing.Unlock()
	if !quiet {
		return false
	}
	a, err := loadFrom(s.home, true)
	return err == nil && !a.settings.AskUpdate
}

// renew puts the new version in the place of this one, which then ends. serve starts the new one. Without asked, it does so
// only while nobody would notice, because a task may have begun while it waited.
func (s *server) renew(asked bool) error {
	s.working.Lock() // An action finishes first, and none begins after it.
	u := s.newest()
	if s.renewed.Load() || u == nil || u.ByHand || !asked && !s.unnoticed() {
		s.working.Unlock()
		return sorry("there is no new version ready")
	}
	place, err := installedAt()
	if err == nil {
		err = swap(nextTo(place, u.Version), place)
	}
	if err != nil {
		s.showing.Lock()
		s.update = &Update{Version: u.Version, ByHand: true}
		s.showing.Unlock()
		s.working.Unlock()
		return sorryf("herdctrl could not put the new version in place: %w", err)
	}
	s.program = programOf(place)
	s.renewed.Store(true)
	return nil // working stays locked, because this herdctrl does nothing more.
}
