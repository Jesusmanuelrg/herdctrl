package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"herdctrl/internal/check"
)

// raw is what Go, the system, git, a proxy and the inside of herdctrl say, and what no person should read.
var raw = regexp.MustCompile(`(?i)\bEOF\b|exit status|signal: |dial tcp|lookup |no such (host|file)|connection (refused|reset)|deadline exceeded|context canceled|broken pipe|invalid character|unmarshal|json\b|cannot parse|fatal:|error: |permission denied|input/output|no space left|goroutine|panic|nil pointer|runtime error|0x[0-9a-f]{4}|<html|<h1|bad gateway|service unavailable|internal server|HTTP/?\s?[1-5]|\b(4\d\d|50\d) [A-Z]|\.go:\d|/\.herdctrl|/herdctrl/|\.json\b|refs/|cat-file|rev-parse|ls-remote`)

func noneRaw(t *testing.T, what, text string) {
	t.Helper()
	if found := raw.FindString(text); found != "" || strings.TrimSpace(text) == "" {
		t.Errorf("%s: a person reads %q in %q", what, found, text)
	}
}

// remoteThat is a project whose remote is at this address.
func remoteThat(t *testing.T, address string) repo {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q", dir}, {"-C", dir, "remote", "add", "origin", address}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	r := at(dir)
	r.remote = "origin"
	return r.within(20 * time.Second).(repo)
}

func answers(t *testing.T, status int, text string) *httptest.Server {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		fmt.Fprint(w, text)
	}))
	t.Cleanup(s.Close)
	return s
}

const proxySays = "<html><head><title>502 Bad Gateway</title></head><body><h1>502 Bad Gateway</h1></body></html>"

// Each way to fail happens for real where that is cheap. A person then reads what happened and what to do, and never what a
// program said, which is kept for whoever helps.
func TestEveryFailureHasWords(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	list := func(address string) error {
		_, err := remoteThat(t, address).boxes(20 * time.Second)
		return err
	}
	site := func(status int, text string) error {
		var into struct{ Key []byte }
		return Cloud{URL: answers(t, status, text).URL}.call("GET", "/", nil, &into)
	}
	closed := answers(t, 200, "")
	closed.Close()
	cut := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "100")
		fmt.Fprint(w, "{")
	}))
	defer cut.Close()
	over := make(chan struct{})
	hangs := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-over }))
	defer hangs.Close()
	defer close(over)
	quick := func(url string) error {
		_, err := Cloud{URL: url}.request("GET", "/", nil, 1<<10, time.Second, time.Second)
		return err
	}
	ran := func(name string, args ...string) error { return exec.Command(name, args...).Run() }
	broken := func(name string) error {
		if err := os.WriteFile(filepath.Join(home, name), []byte("{\"half"), 0o600); err != nil {
			t.Fatal(err)
		}
		defer os.Remove(filepath.Join(home, name))
		return (&app{home: home}).read(name, new(any))
	}
	_, noHost := net.DialTimeout("tcp", "nobody.invalid:80", 5*time.Second)
	_, noFile := os.ReadFile(filepath.Join(home, "gone", "notes.txt"))
	expired, stop := context.WithTimeout(context.Background(), 0)
	defer stop()
	var half struct{ A int }

	for name, c := range map[string]struct {
		err  error
		says string
	}{
		"a remote that is gone":          {list(filepath.Join(t.TempDir(), "gone.git")), "git can't open the server of this project"},
		"a remote without a name":        {list("https://nobody.invalid/acme/web.git"), "can't be reached"},
		"a remote that refuses":          {list(closed.URL + "/acme/web.git"), "can't be reached"},
		"a remote behind a broken proxy": {list(answers(t, 502, proxySays).URL + "/web.git"), "can't be reached"},
		"a remote that wants a login":    {list(answers(t, 403, "no").URL + "/web.git"), "git can't open the server"},
		"a remote that is no git":        {list(answers(t, 404, "no").URL + "/web.git"), "git can't open the server"},
		"git does not know an option":    {func() error { _, err := remoteThat(t, "x").run(nil, "status", "--no-such-option"); return err }(), "too old"},
		"a host key that changed":        {gitFailed{"fetch", "@@@ WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED! @@@\nHost key verification failed.\nfatal: Could not read from remote repository.", errors.New("exit status 128")}, "before you agree"},
		"a key that ssh refuses":         {gitFailed{"push", "git@github.com: Permission denied (publickey).\nfatal: Could not read from remote repository.", errors.New("exit status 128")}, "may push to it"},
		"a disk that is full for git":    {gitFailed{"fetch", "fatal: write error: No space left on device", errors.New("exit status 128")}, "disk is full"},
		"a lock of git":                  {gitFailed{"add", "fatal: Unable to create '/x/.git/index.lock': File exists.\n\nAnother git process seems to be running", errors.New("exit status 128")}, "at work in this project"},
		"a Mac without its tools":        {gitFailed{"rev-parse", "xcode-select: note: No developer tools were found", errors.New("exit status 1")}, "xcode-select --install"},
		"git says something new":         {as(check.Git, gitFailed{"push", "fatal: the moon is full", errors.New("exit status 128")}), "Run git status"},
		"the site behind a proxy":        {site(502, proxySays), "does not work right now"},
		"the site starts again":          {site(503, ""), "does not work right now"},
		"the site breaks in JSON":        {site(500, `{"oops":true}`), "does not work right now"},
		"the site had enough":            {site(429, ""), "Wait a minute"},
		"a hotel's page":                 {site(200, "<html>Welcome to our hotel</html>"), "can't read"},
		"the site leads elsewhere":       {site(302, ""), "can't use"},
		"the site says no in words":      {site(400, `{"error":"This code was used already. Make a new one."}`), "This code was used already"},
		"the site is off":                {quick(closed.URL), "can't be reached"},
		"half an answer":                 {quick(cut.URL), "broke off"},
		"no answer":                      {quick(hangs.URL), "gives no answer"},
		"GitHub is down":                 {as(check.GitHub, ghFailed("gh: Bad Gateway (HTTP 502)", errors.New("exit status 1"))), "GitHub does not work"},
		"GitHub had enough":              {as(check.GitHub, ghFailed("gh: API rate limit exceeded for user ID 1. (HTTP 403)", errors.New("exit status 1"))), "too many questions"},
		"GitHub is away":                 {as(check.GitHub, ghFailed("error connecting to api.github.com\ncheck your internet connection", errors.New("exit status 1"))), "GitHub can't be reached"},
		"GitHub says something new":      {as(check.GitHub, ghFailed("", errors.New("exit status 1"))), "GitHub gave no answer"},
		"no program":                     {ran("no-such-agent"), "no-such-agent is not on this computer"},
		"a program that ends badly":      {ran("sh", "-c", "exit 3"), "no words for"},
		"no address in the net":          {noHost, "internet connection"},
		"time ran out":                   {expired.Err(), "too long"},
		"a file that went":               {noFile, "notes.txt"},
		"no right to a file":             {&fs.PathError{Op: "open", Path: "/srv/web/app.txt", Err: syscall.EACCES}, "app.txt"},
		"no right to herdctrl's folder":  {&fs.PathError{Op: "open", Path: filepath.Join(ownFolder(t), "key"), Err: syscall.EACCES}, "its own folder"},
		"a disk that is full":            {&fs.PathError{Op: "write", Path: "/srv/web/app.txt", Err: syscall.ENOSPC}, "disk is full"},
		"settings that are damaged":      {broken(settingsFile), "your settings"},
		"people that are damaged":        {broken(peopleFile), "list of your people"},
		"a file nobody knows":            {broken("other.json"), "own files"},
		"an answer that is no JSON":      {json.Unmarshal([]byte("<html>"), &half), "no words for"},
		"an answer that stops":           {io.ErrUnexpectedEOF, "no words for"},
		"herdctrl breaks":                {crashed("runtime error: index out of range"), "broke inside herdctrl"},
		"several at once":                {errors.Join(sorry("the task was not sent"), as(check.Git, gitFailed{"push", "fatal: unable to access 'x': Could not resolve host: x", errors.New("exit status 128")}), io.EOF), "the task was not sent. The server of this project can't be reached"},
		"one in the other":               {sorryf("your answer could not go to %s.\n%w", "acme", io.EOF), "could not go to acme"},
	} {
		if c.err == nil {
			t.Errorf("%s: nothing failed", name)
			continue
		}
		text := inWords(c.err)
		noneRaw(t, name, text)
		if !strings.Contains(text, c.says) {
			t.Errorf("%s: %q does not say %q", name, text, c.says)
		}
		if exact := exactly(home, c.err); exact == "" && raw.MatchString(c.err.Error()) {
			t.Errorf("%s: %q is lost", name, c.err)
		}
	}

	if runtime.GOOS == "linux" { // Here a disk can be full without filling one.
		if err := os.WriteFile("/dev/full", []byte("x"), 0o600); !strings.Contains(inWords(err), "disk is full") {
			t.Errorf("a full disk: %v is %q", err, inWords(err))
		}
	}
}

func ownFolder(t *testing.T) string {
	home, err := ownHome()
	if err != nil {
		t.Fatal(err)
	}
	return home
}

// Without git nothing works, and then it has to say so and not that a project is no project.
func TestWithoutGitItSaysSo(t *testing.T) {
	a := &app{home: t.TempDir()}
	dir := remoteThat(t, "x").top
	if _, err := a.checkout(filepath.Join(dir, "gone")); !strings.Contains(inWords(err), "there is no folder with this path") {
		t.Errorf("a folder that is gone: %q", inWords(err))
	}
	if _, err := a.checkout(t.TempDir()); inWords(err) != "this is not a git checkout of a project" {
		t.Errorf("a folder without git: %q", inWords(err))
	}
	t.Setenv("PATH", t.TempDir())
	if _, err := a.checkout(dir); !strings.Contains(inWords(err), "Install it from git-scm.com") {
		t.Errorf("without git: %q", inWords(err))
	}
}

// What a program said may not find another way out: errors for people are made with sorry, and only sorry.go turns one into text.
// Whoever adds a place here says why no person reads it.
func TestOnlyOnePlaceTurnsErrorsIntoWords(t *testing.T) {
	t.Parallel()
	inside := map[string]string{
		"git.go run":                "words come from gitFailed and check.Silent",
		"git.go stage":              "it looks for the name of a folder in what git said",
		"git.go fetchBoxes":         "it looks for a word in what git said",
		"github.go readPublic":      "the exact text beside the words",
		"files.go read":             "damaged and check.Files have the words",
		"app.go loadFrom":           "damaged has the words",
		"main.go crashed":           "check.Crash has the words",
		"main.go wrongOption":       "it looks for the name of an option",
		"main.go ":                  "errOption is only for errors.Is",
		"usage.go codexUsage":       "the exact text beside the words",
		"os_unix.go terminal":       "it comes beside words",
		"os_darwin.go openTerminal": "terminal puts words beside it",
		"os_darwin.go unpack":       "only for the log of an update",
		"take.go take":              "it only goes to the details",
		"machine.go lookAtMachine":  "it is in words already, or only for the details",
	}
	files, _ := filepath.Glob("*.go")
	found := map[string]bool{}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") || file == "sorry.go" {
			continue
		}
		set := token.NewFileSet()
		tree, err := parser.ParseFile(set, file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range tree.Decls {
			name := ""
			if f, ok := d.(*ast.FuncDecl); ok {
				if name = f.Name.Name; name == "Error" {
					continue
				}
			}
			ast.Inspect(d, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				s, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				of, _ := s.X.(*ast.Ident)
				if s.Sel.Name == "Error" && len(call.Args) == 0 || of != nil && (of.Name == "errors" && s.Sel.Name == "New" || of.Name == "fmt" && s.Sel.Name == "Errorf") {
					at := file + " " + name
					if found[at] = true; inside[at] == "" {
						t.Errorf("%s: use sorry, sorryf, inWords or explain", set.Position(n.Pos()))
					}
				}
				return true
			})
		}
	}
	for at := range inside {
		if !found[at] {
			t.Errorf("%s needs no exception any more", at)
		}
	}
}

// ofTheInside are words that only we know, and names for herdctrl.com that a person does not.
var ofTheInside = regexp.MustCompile(`(?i)\b(box|digest|hash|sum|keeper|vault|marks|ref|refs|nonce|payload|database|sandbox id|bytes|the cloud(?: [^m]|$)|the site|the line|herdctrl's site|herdctrl's line|Boat|JSON|HTTP|stdin|stderr|exit code|status code)\b`)

func TestWhatWeWriteDoesNotShowTheInside(t *testing.T) {
	t.Parallel()
	files, _ := filepath.Glob("*.go")
	seen := 0
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		set := token.NewFileSet()
		tree, err := parser.ParseFile(set, file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(tree, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if f, ok := call.Fun.(*ast.Ident); !ok || !slices.Contains([]string{"sorry", "sorryf", "sorryAs", "sorryFor", "words"}, f.Name) {
				return true
			}
			for _, arg := range call.Args {
				if l, ok := arg.(*ast.BasicLit); ok && l.Kind == token.STRING {
					text, _ := strconv.Unquote(l.Value)
					if seen++; ofTheInside.MatchString(text) || raw.MatchString(text) {
						t.Errorf("%s: %q", set.Position(l.Pos()), text)
					}
				}
			}
			return true
		})
	}
	if seen < 150 {
		t.Errorf("it read only %d texts", seen)
	}
	for kind, text := range ofFault {
		if !kind.Known() || ofTheInside.MatchString(text) || raw.MatchString(text) {
			t.Errorf("%s: %q", kind, text)
		}
	}
	for _, s := range gitSays {
		if ofTheInside.MatchString(s.text) || raw.MatchString(s.text) {
			t.Errorf("git: %q", s.text)
		}
	}
}

// The exact text is for asking for help, so it is there once, not for ever, and opens nothing.
func TestTheDetailsStayWithoutSecrets(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	a, err := loadFrom(home, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.write(cloudFile, Cloud{Session: "the-session-of-this-computer"}); err != nil {
		t.Fatal(err)
	}
	key := base64.StdEncoding.EncodeToString(a.me.seed)
	err = gitFailed{"fetch", "fatal: unable to access 'https://ana:hunter2hunter2@git.example/web.git': key " + key + " the-session-of-this-computer ghp_" + strings.Repeat("a1B2", 9), errors.New("exit status 128")}
	explain(home, err)
	explain(home, err)
	all := readDetails(home)
	if len(all) != 1 {
		t.Fatalf("%d are there: %+v", len(all), all)
	}
	text := detailsOf(all...)
	says(t, text, "git fetch failed", "exit status 128", "git.example", "herdctrl "+version)
	silent(t, text, "hunter2", strings.TrimRight(key, "="), "the-session-of-this-computer", "a1B2a1B2")
	for i := range mostDetails + 5 {
		explain(home, fmt.Errorf("strange %d", i))
	}
	if all = readDetails(home); len(all) != mostDetails || all[len(all)-1].Text != fmt.Sprintf("strange %d", mostDetails+4) {
		t.Errorf("%d are there, the last is %q", len(all), all[len(all)-1].Text)
	}
	explain(home, sorry("you read all of this"))
	if len(readDetails(home)) != mostDetails || readDetails(home)[mostDetails-1].Text == "you read all of this" {
		t.Error("what a person read already is in the details")
	}
	if !slices.Contains(ownFiles, detailsFile) {
		t.Error("uninstall leaves the details")
	}
}

func init() {
	orders["break"] = func(*server, order) (any, error) { panic("runtime error: something private") }
}

// The addresses of the app's own small server, as a person can open them by hand or from an old link, and as a website could.
func TestAWrongAddressShowsAPageOfOurs(t *testing.T) {
	t.Parallel()
	s := &server{home: t.TempDir(), key: "the-right-key", host: "127.0.0.1:4711"}
	get := func(method, host, path, key string, person bool, body string) *httptest.ResponseRecorder {
		q := httptest.NewRequest(method, path, strings.NewReader(body))
		q.Host = host
		q.Header.Set("X-Herdctrl-Key", key)
		if person {
			q.Header.Set("Sec-Fetch-Mode", "navigate")
			q.Header.Set("Sec-Fetch-Dest", "document")
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, q)
		return w
	}
	const ours, theirs = "Open herdctrl itself", "404 page not found\n"
	for name, c := range map[string]struct {
		host, path string
		person     bool
		status     int
		says       string
	}{
		"a wrong path":              {s.host, "/nothing", true, 404, ours},
		"the view by hand":          {s.host, "/view", true, 404, ours},
		"localhost by hand":         {"localhost:4711", "/", true, 404, ours},
		"a sign-in that is over":    {s.host, "/signed?code=x&state=y", true, 400, "This sign-in is over"},
		"a sign-in without a state": {s.host, "/signed", true, 400, "This sign-in is over"},
		"a script":                  {s.host, "/nothing", false, 404, theirs},
		"another name for us":       {"evil.example:4711", "/", true, 404, theirs},
		"another name, the view":    {"evil.example:4711", "/view", true, 404, theirs},
		"localhost, another port":   {"localhost:80", "/", true, 404, theirs},
		"a script on localhost":     {"localhost:4711", "/", false, 404, theirs},
	} {
		w := get("GET", c.host, c.path, "", c.person, "")
		if text := w.Body.String(); w.Code != c.status || !strings.Contains(text, c.says) || c.says == theirs && text != theirs {
			t.Errorf("%s: %d %.300s", name, w.Code, text)
		} else if c.says != theirs {
			_, head, _ := strings.Cut(text, "<h1>")
			noneRaw(t, name, strings.NewReplacer("</h1><p>", " ", "</p></html>", "").Replace(head))
			silent(t, text, s.key)
		}
	}

	// Whatever breaks, the page gets words.
	for name, body := range map[string]string{"a break": `{"Do":"break"}`, "no order": `{"Do":"dance"}`, "no JSON": `{"Do`} {
		w := get("POST", s.host, "/do", s.key, false, body)
		var no struct{ Problem, Details string }
		if err := json.Unmarshal(w.Body.Bytes(), &no); err != nil || w.Code < 400 {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
		noneRaw(t, name, no.Problem)
		if name == "a break" && (w.Code != 500 || !strings.Contains(no.Details, "something private")) {
			t.Errorf("%s: %d, and the details are %q", name, w.Code, no.Details)
		}
	}
}

// The whole way, in the app and on the command line, while one thing after the other is broken.
func TestNothingRawReachesAPerson(t *testing.T) {
	t.Parallel()
	c, ana := newCloud(t), people(t, "ana", "jan")[0]
	var broken atomic.Bool
	inner := c.Config.Handler
	c.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if broken.Load() {
			w.WriteHeader(502)
			fmt.Fprint(w, proxySays)
			return
		}
		inner.ServeHTTP(w, q)
	})
	ana.env = append(ana.env, c.env()...)
	r := ana.app()
	r.do(order{Do: "add project", Path: ana.checkout})
	r.do(order{Do: "link cloud", Note: "K7QM-2XRD"})
	r.until("ready", func(v CloudView) bool { return v.Ready })
	home := filepath.Join(ana.dir, "herdctrl")

	shows := func(what string, wanted ...string) {
		t.Helper()
		v, problem := r.ask(order{Do: "look"})
		all := []string{problem, v.Problem}
		if v.Cloud != nil {
			all = append(all, v.Cloud.Problem)
		}
		for _, p := range v.Projects {
			all = append(all, p.Problem)
		}
		for _, g := range v.Agents {
			all = append(all, g.Problem)
		}
		text := strings.Join(slices.DeleteFunc(all, func(s string) bool { return s == "" }), "\n")
		if text != "" {
			noneRaw(t, what+", in the app", text)
		}
		says(t, text, wanted...)
	}
	types := func(what, wanted string, args ...string) {
		t.Helper()
		out, err := ana.try(args...)
		if err == nil {
			t.Errorf("%s: herdctrl %v worked", what, args)
		}
		noneRaw(t, what+", typed", out)
		says(t, out, wanted)
	}

	broken.Store(true)
	if v, _ := r.ask(order{Do: "look"}); !v.Away {
		t.Error("it does not say that herdctrl.com is away")
	}
	shows("a site behind a proxy")
	if _, problem := r.ask(order{Do: "retry cloud"}); problem != "" {
		noneRaw(t, "trying again", problem)
	}
	if _, problem := r.ask(order{Do: "link cloud", Note: "K7QM-2XRD"}); !strings.Contains(problem, "herdctrl.com does not work right now") {
		t.Errorf("linking says %q", problem)
	}
	broken.Store(false)

	url := ana.git("remote", "get-url", "origin")
	ana.git("remote", "set-url", "origin", filepath.Join(ana.dir, "gone.git"))
	shows("a remote that is gone", "git can't open the server of this project")
	out, _ := ana.try("tasks")
	noneRaw(t, "a remote that is gone, typed", out)
	says(t, out, "git can't open the server of this project")
	ana.git("remote", "set-url", "origin", url)

	types("a wrong option", "there is no option --loud", "tasks", "--loud")
	types("an option without a value", "--note needs something", "pass", "--note")
	types("a word nobody knows", "unknown command", "dance")

	settings, err := os.ReadFile(filepath.Join(home, settingsFile))
	if err != nil {
		t.Fatal(err)
	}
	write := func(data []byte) {
		if err := os.WriteFile(filepath.Join(home, settingsFile), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write([]byte("{\"half"))
	shows("damaged settings", "can't read your settings", "It changed nothing")
	types("damaged settings", "can't read your settings", "tasks")
	write(settings)
	shows("all is well again")

	if err := os.Rename(ana.checkout, ana.checkout+"-moved"); err != nil {
		t.Fatal(err)
	}
	shows("a project that moved", "there is no folder with this path")
	_ = os.Rename(ana.checkout+"-moved", ana.checkout)

	out = ana.herdctrl("details")
	says(t, out, "herdctrl "+version, "git ", settingsFile)
	silent(t, out, "K7QM-2XRD", ana.dir+"/secret")
}

// A machine that takes long says so, and is ready by itself once it is there.
func TestACloudMachineThatDoesNotStart(t *testing.T) {
	t.Parallel()
	c, ana := newCloud(t), people(t, "ana", "jan")[0]
	var stuck atomic.Bool
	stuck.Store(true)
	inner := c.Config.Handler
	c.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Path == "/api/cloud/key" && stuck.Load() {
			time.Sleep(3 * time.Second)
			return
		}
		inner.ServeHTTP(w, q)
	})
	ana.env = append(append(ana.env, c.env()...), "HERDCTRL_CLOUD_WAITS=1s")
	r := ana.app()
	r.do(order{Do: "add project", Path: ana.checkout})
	r.do(order{Do: "link cloud", Note: "K7QM-2XRD"})
	r.until("said to take long", func(v CloudView) bool {
		return !v.Ready && strings.Contains(v.Problem, "longer than usual") && strings.Contains(v.Problem, "tries again by itself")
	})
	stuck.Store(false)
	r.do(order{Do: "look"})
	r.until("ready", func(v CloudView) bool { return v.Ready && v.Problem == "" })
}
