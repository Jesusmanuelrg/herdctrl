package main

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"herdctrl/internal/check"
)

// telling is an app that is linked with a line, and lets it hear what goes wrong.
func telling(t *testing.T) (*app, *wire) {
	w := newWire(t)
	w.computers["mine"] = &computer{}
	return &app{home: t.TempDir(), settings: Settings{Tell: true}, site: Cloud{URL: w.URL, Session: "mine"}}, w
}

func (w *wire) heard() []string {
	w.Lock()
	defer w.Unlock()
	return w.broke
}

const private = "/Users/ana/secret-shop: ghp_abcdef could not merge payroll.go"

func TestNothingIsToldWithoutAYes(t *testing.T) {
	t.Parallel()
	if tellUsual || defaults().Tell {
		t.Fatal("herdctrl tells before anyone said yes")
	}
	now := time.Now()
	for name, change := range map[string]func(*app){
		"off": func(a *app) { a.settings.Tell = false }, "a cloud machine": func(a *app) { a.site.Machine = true },
	} {
		a, w := telling(t)
		change(a)
		a.notes(as(check.Git, errors.New(private)), now)
		if exists(filepath.Join(a.home, troubleFile)) {
			t.Errorf("%s: it was written down", name)
		}
		a.tell(now)
		if got := w.heard(); got != nil {
			t.Errorf("%s: the site heard %v", name, got)
		}
	}

	// Before the computer is linked there is nobody to tell. It waits, because linking is what may have failed.
	a, w := telling(t)
	a.site.Session = ""
	a.notes(as(check.Link, errCut), now)
	a.tell(now)
	if got := w.heard(); got != nil {
		t.Errorf("the site heard %v from a computer that is not linked", got)
	}
	a.site.Session = "mine"
	a.tell(now)
	if got := w.heard(); len(got) != 1 || !strings.Contains(got[0], `[{"Kind":"link","N":1}]`) {
		t.Errorf("once it is linked, the site heard %v", got)
	}

	// What waited is gone once it is switched off.
	a, w = telling(t)
	a.notes(as(check.Git, errors.New(private)), now)
	a.settings.Tell = false
	a.tell(now)
	a.settings.Tell = true
	a.tell(now)
	if got := w.heard(); got != nil || exists(filepath.Join(a.home, troubleFile)) {
		t.Errorf("the site heard %v", got)
	}
}

func TestOnlyWordsOfTheListAreTold(t *testing.T) {
	t.Parallel()
	a, w := telling(t)
	now := time.Now()
	for i, err := range []error{
		as(check.Git, errors.New(private)),
		fmt.Errorf("around it: %w", as(check.Git, errors.New(private))), // the same kind in the same hour
		errors.Join(errors.New(private), as(check.Files, errors.New(private))),
		errors.New(private), nil, as(check.Fault(private), errors.New("made up")),
		as(check.NotSent, refusal{403, "", private}), as(check.NotSent, errAway), errUnlinked, errCut,
	} {
		a.notes(err, now.Add(time.Duration(i)*time.Second))
	}
	a.notes(as(check.Git, errors.New(private)), now.Add(61*time.Minute))
	a.tell(now.Add(62 * time.Minute))
	want := fmt.Sprintf(`{"Version":%q,"System":%q,"Faults":[{"Kind":"files","N":1},{"Kind":"git","N":2},{"Kind":"site","N":1}]}`, version, runtime.GOOS)
	if got := w.heard(); len(got) != 1 || got[0] != want {
		t.Fatalf("the site heard %v, not %s", got, want)
	}

	// It counts anew, and the site hears nothing more within the hour.
	a.notes(as(check.Start, errors.New(private)), now.Add(63*time.Minute))
	a.tell(now.Add(64 * time.Minute))
	if got := w.heard(); len(got) != 1 {
		t.Fatalf("it was asked twice in an hour: %v", got)
	}
	a.tell(now.Add(123 * time.Minute))
	if got := w.heard(); len(got) != 2 || !strings.Contains(got[1], `[{"Kind":"start","N":1}]`) {
		t.Fatalf("then it heard %v", got)
	}
}

func TestASiteThatIsAwayOrOldDoesNoHarm(t *testing.T) {
	t.Parallel()
	a, w := telling(t)
	now, site := time.Now(), a.site.URL
	a.notes(as(check.Git, errors.New(private)), now)
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	a.site.URL = gone.URL
	a.tell(now)
	a.site.URL = site
	w.Lock()
	w.old = true
	w.Unlock()
	a.tell(now.Add(time.Minute)) // It waits for an hour after each try.
	if got := w.heard(); got != nil {
		t.Fatalf("too early: %v", got)
	}
	a.tell(now.Add(2 * time.Hour)) // What waited arrives, and a site that does not know the question is not asked for ever.
	a.tell(now.Add(4 * time.Hour))
	if got := w.heard(); len(got) != 1 {
		t.Fatalf("the old site heard %v", got)
	}

	// A file that nobody can read is no trouble either.
	if err := os.WriteFile(filepath.Join(a.home, troubleFile), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	a.tell(now.Add(6 * time.Hour))
	a.notes(as(check.Git, errors.New(private)), now.Add(6*time.Hour))
	a.tell(now.Add(6 * time.Hour))
	if got := w.heard(); len(got) != 2 {
		t.Fatalf("after a damaged file it heard %v", got)
	}
}

// The site reads the version and the system from this, and an old site does not look.
func TestEachRequestSaysWhichHerdctrlAsks(t *testing.T) {
	t.Parallel()
	var said string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) { said = q.UserAgent() }))
	defer s.Close()
	_, _ = Cloud{URL: s.URL}.request("GET", "/", nil, 1, time.Minute, time.Minute)
	if !regexp.MustCompile(`^herdctrl/\d+\.\d+\.\d+ \((darwin|linux|windows)\)$`).MatchString(said) {
		t.Errorf("it said %q", said)
	}
}

// The whole way: the switch in the app, an error in it, and what leaves the computer.
func TestTheSwitchInSettings(t *testing.T) {
	t.Parallel()
	c, ana := newCloud(t), people(t, "ana", "jan")[0]
	ana.env = append(ana.env, c.env()...)
	ana.hasGravity() // The one that is not signed in gives no usage, which is a fault too.
	r := ana.app()
	r.do(order{Do: "add project", Path: ana.checkout})
	r.do(order{Do: "link cloud", Note: "K7QM-2XRD"})
	r.until("ready", func(v CloudView) bool { return v.Ready })
	kept := filepath.Join(ana.dir, "herdctrl", troubleFile)
	if out, err := exec.Command("git", "-C", ana.checkout, "remote", "set-url", "origin", filepath.Join(ana.dir, "secret-shop")).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	v, _ := r.ask(order{Do: "look"})
	time.Sleep(3 * time.Second)
	if v.Settings.Tell || !slices.ContainsFunc(v.Projects, func(p Project) bool { return p.Problem != "" }) || exists(kept) || c.line.heard() != nil {
		t.Fatalf("while it is off: %+v, the site heard %v", v.Projects, c.line.heard())
	}
	s := v.Settings
	s.Tell = true
	r.ask(order{Do: "settings", Settings: &s})
	r.ask(order{Do: "look"})
	r.until("told", func(CloudView) bool { return c.line.heard() != nil })
	want := fmt.Sprintf(`{"Version":%q,"System":%q,"Faults":[{"Kind":"git","N":1}]}`, version, runtime.GOOS)
	if got := c.line.heard(); len(got) != 1 || got[0] != want {
		t.Errorf("the site heard %v, not %s", got, want)
	}
	s.Tell = false
	r.ask(order{Do: "settings", Settings: &s})
	r.ask(order{Do: "look"})
	r.until("forgotten", func(CloudView) bool { return !exists(kept) })
}
