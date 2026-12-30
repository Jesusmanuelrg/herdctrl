package main

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"time"

	"herdctrl/internal/check"
	"herdctrl/internal/pact"
)

// tellUsual is whether herdctrl tells its site what goes wrong here before the person chose. It is the only place for that.
const tellUsual = false

const (
	troubleAgain = time.Hour        // One kind counts once in this time, and the site hears at most this often.
	troubleWait  = 10 * time.Second // for the site, which nobody here waits for
)

// trouble is an error with the word that the site may hear about it. The person reads the same as without it.
type trouble struct {
	kind check.Fault
	error
}

func (t trouble) Unwrap() error { return t.error }

func as(kind check.Fault, err error) error {
	if err == nil {
		return nil
	}
	return trouble{kind, err}
}

// faultOf is that word, or nothing: when the site said no it knows already, and being offline is no trouble of herdctrl's.
func faultOf(err error) check.Fault {
	var t trouble
	half := errors.Is(err, errCut) || errors.Is(err, errSilent) // The site was there, but gave no whole answer.
	switch {
	case errors.As(err, new(refusal)), errors.Is(err, errAway) && !half, errors.Is(err, errUnlinked):
		return ""
	case errors.As(err, &t):
		return t.kind
	case half:
		return check.Site
	}
	return ""
}

// troubles is what waits for the site. It has the words of check.Fault, and nothing about what they happened to.
type troubles struct {
	Sent time.Time
	Last map[check.Fault]time.Time
	N    map[check.Fault]int
}

var troubleBusy sync.Mutex

// tells says whether the person lets herdctrl tell. A cloud machine never does, because its site sees it anyway.
func (a *app) tells() bool { return a.settings.Tell && !a.site.Machine }

// notes remembers the word for an error, when the person allows that. It never fails anything.
func (a *app) notes(err error, now time.Time) {
	kind := faultOf(err)
	if kind == "" || !a.tells() {
		return
	}
	troubleBusy.Lock()
	defer troubleBusy.Unlock()
	var t troubles
	if a.read(troubleFile, &t) != nil {
		t = troubles{} // It is damaged, and nobody misses it.
	}
	if since := now.Sub(t.Last[kind]); since >= 0 && since < troubleAgain || t.N[kind] >= pact.MostFaults {
		return
	}
	if t.N == nil {
		t.N = map[check.Fault]int{}
	}
	if t.Last == nil {
		t.Last = map[check.Fault]time.Time{}
	}
	t.N[kind], t.Last[kind] = t.N[kind]+1, now
	_ = a.write(troubleFile, t)
}

// notes is the same for the app, which keeps no settings itself.
func (s *server) notes(err error) {
	if faultOf(err) == "" {
		return
	}
	if a, bad := load(true); bad == nil {
		a.notes(err, time.Now())
	}
}

// tell sends what waits. Without the person's yes it deletes that instead. Whatever the site answers, it is over with that,
// also for a site that does not know the question, and only when nothing came there it goes again later.
func (a *app) tell(now time.Time) {
	if !a.tells() {
		_ = os.Remove(filepath.Join(a.home, troubleFile))
		return
	}
	if a.site.Session == "" { // What went wrong with linking goes once that worked.
		return
	}
	t, ok := a.waits(now)
	if !ok {
		return
	}
	type fault struct {
		Kind check.Fault
		N    int
	}
	in := struct {
		Version, System string
		Faults          []fault
	}{Version: version, System: runtime.GOOS}
	for _, kind := range slices.Sorted(maps.Keys(t.N)) {
		if kind.Known() && t.N[kind] > 0 {
			in.Faults = append(in.Faults, fault{kind, min(t.N[kind], pact.MostFaults)})
		}
	}
	if len(in.Faults) == 0 {
		return
	}
	_, err := a.site.request("POST", "/line/faults", in, 1<<10, troubleWait, troubleWait)
	if errors.Is(err, errAway) && !errors.Is(err, errCut) && !errors.Is(err, errSilent) {
		return
	}
	troubleBusy.Lock()
	defer troubleBusy.Unlock()
	var later troubles // More can have come since.
	if a.read(troubleFile, &later) != nil {
		return
	}
	for kind, n := range t.N {
		if later.N[kind] -= n; later.N[kind] <= 0 {
			delete(later.N, kind)
		}
	}
	_ = a.write(troubleFile, later)
}

// waits is what to send now. It writes down first that it goes, so that a site which is away is not asked again and again.
func (a *app) waits(now time.Time) (t troubles, ok bool) {
	troubleBusy.Lock()
	defer troubleBusy.Unlock()
	if a.read(troubleFile, &t) != nil || len(t.N) == 0 {
		return t, false
	}
	if since := now.Sub(t.Sent); since >= 0 && since < troubleAgain {
		return t, false
	}
	t.Sent = now
	return t, a.write(troubleFile, t) == nil
}
