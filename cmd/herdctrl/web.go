package main

import (
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	ui "herdctrl/app"
)

var page, kit = ui.Page, ui.Kit

const lookEvery = time.Minute

// pause is shorter while someone probably waits for the answer to an invitation they just sent.
func (v View) pause(now time.Time) time.Duration {
	if slices.ContainsFunc(v.Invites, func(i InviteView) bool { return i.State == "open" && now.Sub(i.Made) < 30*time.Minute }) {
		return 5 * time.Second
	}
	return lookEvery
}

// pageScripts lets the browser run only the page's own scripts, by their hashes.
var pageScripts = func() string {
	var out []string
	for _, m := range regexp.MustCompile(`(?s)<script[^>]*>(.*?)</script>`).FindAllSubmatch(page, -1) {
		sum := sha256.Sum256(m[1])
		out = append(out, "'sha256-"+base64.StdEncoding.EncodeToString(sum[:])+"'")
	}
	return strings.Join(out, " ")
}()

type server struct {
	home, key, host string
	working         sync.Mutex // one look or action at a time
	watcher         watcher
	waiting         atomic.Bool // a look after a change is about to start
	showing         sync.Mutex
	view            View
	fresh           []sessionFile   // the sessions that changed last, as the last look saw them
	reopened        map[string]bool // sessions this run has continued by itself
	notifies        bool
	release         func() // lets the computer sleep again
	adding          *Adding
	signing         *SigningIn
	asker           *asker // this computer asks my others to be one of them
	askProblem      string
	askedStill      time.Time // when a computer that waits for the person last heard that it is still known
	noteProblem     string    // why the list of people from my other computers is not here
	update          *Update
	seen            time.Time   // when someone last had the page open
	running         atomic.Bool // a task of a teammate works by itself
	renewed         atomic.Bool // the new version is in place
	program         string      // where
	wanted          bool        // someone waits for the new version
	leave           func()      // ends this herdctrl, so that the new one starts
}

// serve runs the watcher and its page until the person stops it, or until the app that started it is gone.
func serve(home string, open bool) error {
	if detach() {
		return nil
	}
	address := filepath.Join(home, addressFile)
	file, err := lockFile(filepath.Join(home, runsFile), 0, 0)
	for tries := 0; errors.Is(err, errLocked); tries++ {
		if url, err := os.ReadFile(address); err == nil {
			show(string(url), open)
			return nil
		}
		// Without an address, the other one is starting or stopping.
		if tries == 100 {
			return sorry("another herdctrl is still stopping. Try again in a moment")
		}
		time.Sleep(100 * time.Millisecond)
		file, err = lockFile(filepath.Join(home, runsFile), 0, 0)
	}
	if err != nil {
		return err
	}
	defer file.Close()
	fullPath()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	s := &server{home: home, key: random(), host: listener.Addr().String(), reopened: map[string]bool{},
		notifies: os.Getenv("HERDCTRL_PARENT") == ""} // The Mac app shows its own notifications.
	url := "http://" + s.host + "/#" + s.key
	if err := writeFile(address, []byte(url)); err != nil {
		return err
	}
	defer os.Remove(address)
	s.watcher.answers = s.answered
	if a, err := loadFrom(home, true); err == nil {
		s.view, _ = a.atOnce() // What is wrong, the first look says.
	}
	if hasSkill() { // This may be a new version, or in a new place.
		_, _ = setSkill(true)
	}
	go func() {
		for followed := (time.Time{}); ; {
			_, _ = s.look(false)
			if time.Since(followed) > 10*time.Minute {
				_ = s.addFollowed()
				followed = time.Now()
			}
			// An invitation may be made during the pause, so ask again whether it is over.
			for looked := time.Now(); ; time.Sleep(time.Second) {
				s.showing.Lock()
				pause := s.view.pause(time.Now())
				s.showing.Unlock()
				if time.Since(looked) >= pause || time.Since(looked) > 5*time.Second && s.ranOut() {
					break
				}
			}
		}
	}()
	go s.waitOnLine()
	web := &http.Server{Handler: s, ReadHeaderTimeout: 10 * time.Second}
	left := make(chan struct{})
	s.leave = func() {
		defer close(left)
		os.Remove(address)
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second) // The page still gets its answer.
		defer cancel()
		_ = web.Shutdown(ctx)
	}
	go s.keepNew()
	if os.Getenv("HERDCTRL_PARENT") != "" {
		go func() {
			_, _ = io.Copy(io.Discard, os.Stdin)                          // It ends when the parent does.
			os.Remove(address)                                            // From now on, a new herdctrl waits for this one to end.
			for tries := 0; tries < 50 && !s.working.TryLock(); tries++ { // Let an action finish, but not a remote that hangs.
				time.Sleep(100 * time.Millisecond)
			}
			web.Close()
		}()
	}
	show(url, open)
	if err := web.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	if !s.renewed.Load() {
		return nil
	}
	<-left
	_ = s.stayAwake(false)
	if os.Getenv("HERDCTRL_PARENT") != "" {
		os.Exit(updatedExit)
	}
	next := exec.Command(s.program, "app", fmt.Sprintf("--open=%t", s.wanted))
	ownGroup(next)
	return next.Start() // It waits for the lock, which this one lets go of last, after the address.
}

func show(url string, open bool) {
	fmt.Println(url)
	if open {
		_ = openURL(url) // The address is printed, so this is only a convenience.
	}
}

// fullPath adds the folders of the person's own shell. An app that was opened from the Dock does not get them.
func fullPath() {
	var out []string
	for _, p := range slices.Concat(filepath.SplitList(os.Getenv("PATH")), shellPath(), morePath()) {
		if filepath.IsAbs(p) && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	os.Setenv("PATH", strings.Join(out, string(os.PathListSeparator)))
	// The watcher has no terminal, so a question about a password must fail and not wait.
	os.Setenv("GIT_TERMINAL_PROMPT", "0")
	os.Setenv("SSH_ASKPASS_REQUIRE", "never")
}

// answered puts what an agent said into the first view, which the others still keep waiting.
func (s *server) answered(said AgentView) {
	s.showing.Lock()
	defer s.showing.Unlock()
	if i := slices.IndexFunc(s.view.Agents, func(a AgentView) bool { return a.Agent == said.Agent }); s.view.Looking && i >= 0 {
		had := s.view.Agents[i]
		said.Plan, said.Shown, said.Said, said.Do = had.Plan, had.Shown, had.Said, had.Do
		s.view.Agents = slices.Clone(s.view.Agents) // An answer with the ones before may still be on its way.
		s.view.Agents[i] = said
	}
}

func (s *server) look(measure bool) (View, error) {
	s.working.Lock()
	defer s.working.Unlock()
	return s.lookNow(measure)
}

func (s *server) lookNow(measure bool) (View, error) {
	v, err := s.watcher.look(time.Now(), measure)
	if err == nil {
		s.drive(&v)
		s.running.Store(s.watcher.auto.id != "")
	}
	if err := s.stayAwake(s.watcher.auto.id != "" || v.Settings.Awake && plugged()); err != nil && v.Problem == "" {
		v.Problem = "this computer may fall asleep meanwhile. Keep it awake in its own settings"
		explain(s.home, err)
	}
	s.showing.Lock()
	defer s.showing.Unlock()
	if err == nil { // What the look found, with what is mine as it is after it. The person may have changed something meanwhile.
		err = v.refresh()
	}
	if err != nil {
		s.view.Problem = explain(s.home, err)
		s.notes(err)
		return s.shown(), err
	}
	v.alert(time.Now())
	v.Alerts = append(v.Alerts, s.watcher.auto.gaveUp...)
	v.Problem = cmp.Or(v.Problem, s.noteProblem)
	s.view = v
	s.fresh = newest(s.watcher.files, 40)
	s.tell(v.Alerts)
	go s.syncCloud(v.Projects, v.Agents)
	for _, t := range v.Tasks {
		reset := v.Settings.WhenReset == "continue" && t.State == "applied" && t.Ready && !t.Resets.IsZero()
		if (t.State == "next" || reset) && !s.reopened[t.ID] {
			s.reopened[t.ID] = true
			if err := s.terminal(t.Project, "continue", t.ID); err != nil {
				s.view.Problem = explain(s.home, err)
				s.notes(err)
			}
		}
	}
	return s.shown(), nil
}

// shown is the view with what the server itself is at. Whoever calls it holds showing.
func (s *server) shown() View {
	v := s.view
	v.Adding, v.SigningIn, v.Update, v.Joining = s.adding, s.signing, s.update, s.joinView()
	if now := s.signing; now != nil && now.URL != "" && time.Now().After(now.until) && (!v.SignedIn || v.Again) { // Nobody came back from the browser.
		v.SigningIn = &SigningIn{Problem: "The sign-in ran out, because it waits for 15 minutes. Nothing changed."}
	}
	return v
}

func (s *server) ServeHTTP(w http.ResponseWriter, q *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if _, port, _ := strings.Cut(s.host, ":"); q.Host == "localhost:"+port && navigates(q) { // Typed by hand. No website has this name.
		notHere(w)
		return
	}
	if q.Host != s.host { // A website under another name could read a page, so it learns nothing.
		http.NotFound(w, q)
		return
	}
	if q.Method == "GET" && q.URL.Path == "/" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'self' 'unsafe-inline'; font-src 'self'; img-src 'self' data:; script-src "+pageScripts+"; connect-src 'self'")
		_, _ = w.Write(page)
		return
	}
	if q.Method == "GET" && strings.HasPrefix(q.URL.Path, "/kit/") { // The browser asks for these without the key, and they say nothing.
		http.ServeFileFS(w, q, kit, q.URL.Path[1:])
		return
	}
	if q.Method == "GET" && q.URL.Path == "/signed" {
		s.signed(w, q)
		return
	}
	// Any web page can reach this port, so only one that knows the key gets an answer.
	if subtle.ConstantTimeCompare([]byte(q.Header.Get("X-Herdctrl-Key")), []byte(s.key)) != 1 {
		if navigates(q) {
			notHere(w)
			return
		}
		http.NotFound(w, q)
		return
	}
	defer func() {
		if broke := recover(); broke != nil {
			err := crashed(broke)
			fmt.Fprintln(os.Stderr, err)
			s.notes(err)
			s.refuse(w, http.StatusInternalServerError, err)
		}
	}()
	var answer any
	var err error
	switch q.Method + " " + q.URL.Path {
	case "GET /view":
		s.showing.Lock()
		if q.Header.Get("X-Herdctrl-Seen") != "" {
			s.seen = time.Now()
		}
		answer = s.shown()
		s.showing.Unlock()
	case "POST /do":
		var o order
		if err = json.NewDecoder(http.MaxBytesReader(w, q.Body, 1<<20)).Decode(&o); err == nil {
			answer, err = s.do(o)
			s.notes(err)
		}
	default:
		http.NotFound(w, q)
		return
	}
	if err != nil {
		s.refuse(w, http.StatusBadRequest, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(answer)
}

// refuse gives the page an error in words, and the exact text only for the person to copy.
func (s *server) refuse(w http.ResponseWriter, status int, err error) {
	no := map[string]string{"Problem": explain(s.home, err)}
	if exact := exactly(s.home, err); exact != "" {
		no["Details"] = detailsOf(detail{time.Now(), exact})
	}
	if errors.As(err, new(noAccess)) {
		no["Kind"] = "no access"
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(no)
}

// navigates says whether a person opened this address, and not a script or a part of a page.
func navigates(q *http.Request) bool {
	return q.Method == "GET" && q.Header.Get("Sec-Fetch-Mode") == "navigate" && q.Header.Get("Sec-Fetch-Dest") == "document"
}

func notHere(w http.ResponseWriter) {
	smallPage(w, http.StatusNotFound, "This page is not here", "Open herdctrl itself. It opens the right page. Nothing changed.")
}

var curly = strings.NewReplacer("'", "’")

// smallPage is a page of ours that only says something.
func smallPage(w http.ResponseWriter, status int, head, text string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; font-src 'self'; img-src data:")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(status)
	sheep, _ := kit.ReadFile("kit/art/sheep.png")
	fmt.Fprintf(w, `<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>herdctrl</title><style>@font-face{font-family:Inter;font-weight:400 600;src:url(/kit/inter.woff2) format("woff2")}:root{color-scheme:light dark;--bg:#fff;--fill:#eaf0e2;--ink:#1b1b1a;--soft:#666663}@media(prefers-color-scheme:dark){:root{--bg:#161616;--fill:#2c332a;--ink:#f4f4f3;--soft:#a6a6a3}}body{background:var(--bg);color:var(--ink);font:17px/1.5 Inter,system-ui,sans-serif;letter-spacing:-.01em;max-width:28em;margin:18vh auto;padding:0 24px}img{image-rendering:pixelated;width:88px;padding:16px 12px;border-radius:24px;background:var(--fill);box-sizing:border-box;display:block;margin:0 0 24px}h1{font-size:30px;line-height:1.15;font-weight:600;letter-spacing:-.035em;margin:0 0 10px}p{color:var(--soft);margin:0;text-wrap:pretty}</style><img src="data:image/png;base64,%s" alt=""><h1>%s</h1><p>%s</p></html>`,
		base64.StdEncoding.EncodeToString(sheep), html.EscapeString(curly.Replace(head)), html.EscapeString(curly.Replace(text)))
}

// again brings what I can change by hand, and my computers, up to date in the view that is shown.
func (s *server) again() {
	s.showing.Lock()
	defer s.showing.Unlock()
	_ = s.view.refresh()
}

func (s *server) lookSoon() {
	if s.waiting.CompareAndSwap(false, true) { // One look is enough for any number of changes.
		go func() {
			s.working.Lock()
			defer s.working.Unlock()
			s.waiting.Store(false)
			_, _ = s.lookNow(false)
		}()
	}
}

// resting says of each agent what its provider said against it.
func (v *View) resting(a *app) {
	for i, g := range v.Agents {
		v.Agents[i].Said, v.Agents[i].Do, v.Agents[i].since = "", "", a.resting[g.Agent].Since
		if why := a.against(g.Agent); why != "" {
			v.Agents[i].Said, v.Agents[i].Do = why.Says(g.Agent)
		}
	}
}

// refresh puts what is mine as it is now, such as people and settings, into a view with what a look found.
func (v *View) refresh() error {
	a, err := load(true)
	if err != nil {
		return err
	}
	v.Details = ""
	if all := readDetails(a.home); len(all) > 0 {
		v.Details = detailsOf(all[max(0, len(all)-5):]...)
	}
	people, projects := v.People, v.Projects
	v.Name, v.Settings, v.People, v.Projects, v.Invites = a.settings.Name, a.settings, nil, nil, a.shownInvites(time.Now())
	v.Skill, v.SignedIn, v.Cloud = hasSkill(), a.known(), a.cloudView()
	v.Again = !v.SignedIn && a.github.Login != ""
	v.Firms = a.firms()
	v.Computers, v.Newcomer = a.computers()
	v.Before = a.onlyBefore()
	if v.SignedIn {
		v.Login = strings.ToLower(a.github.Login)
	}
	for _, p := range a.people {
		shown := PersonView{Person: p, Again: a.again(p)}
		if i := slices.IndexFunc(people, func(x PersonView) bool { return x.Key == p.Key }); i >= 0 {
			shown.Used = people[i].Used
		}
		v.People = append(v.People, shown)
	}
	have := []string{}
	v.Agents = slices.Clone(v.Agents) // An answer with the ones before may still be on its way.
	for i, g := range v.Agents {
		v.Agents[i].Plan, v.Agents[i].Shown = a.plans[g.Agent], a.shown(g.Agent)
		have = append(have, g.Agent)
	}
	v.resting(a)
	for _, path := range a.settings.Projects {
		shown := Project{Path: path, Name: filepath.Base(path)}
		if i := slices.IndexFunc(projects, func(x Project) bool { return x.Path == path }); i >= 0 {
			shown = projects[i]
		}
		shown.People = nil
		for _, p := range a.people {
			if a.worksWith(p, shown.key()) {
				shown.People = append(shown.People, p.Name)
			}
		}
		firm, company := a.firm(ownerOf(shown.key()))
		shown.Uses, shown.Company, shown.Friends = a.uses(shown.key(), have), firm.Org, !company || firm.Personal || !firm.told
		v.Projects = append(v.Projects, shown)
	}
	return nil
}
