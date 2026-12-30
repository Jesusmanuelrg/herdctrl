package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"herdctrl/internal/check"
)

// This is the one place where an error becomes words for a person. What sorry and sorryf make is written for them and passes as
// it is. Everything else, such as what Go, the system, git or a server said, gets a sentence from here, and its exact text goes
// to detailsFile, where the person can copy it when they ask for help.

type regret struct {
	exact error
	form  string
	args  []any
	kin   error
}

func (r *regret) Error() string { return r.exact.Error() }

func (r *regret) Unwrap() []error {
	return slices.DeleteFunc([]error{r.exact, r.kin}, func(e error) bool { return e == nil })
}

func sorry(text string) error { return &regret{exact: errors.New(text), form: "%s", args: []any{text}} }

// sorryf is fmt.Errorf for people. An error in it is raw in Error, and in words for the person.
func sorryf(form string, args ...any) error {
	return &regret{exact: fmt.Errorf(form, args...), form: strings.ReplaceAll(form, "%w", "%s"), args: args}
}

// sorryAs is an error that errors.Is takes for kin, too.
func sorryAs(kin error, text string) error {
	return &regret{exact: errors.New(text), form: "%s", args: []any{text}, kin: kin}
}

// sorryFor is words for an error that has none, whose exact text stays.
func sorryFor(exact error, text string) error {
	if exact == nil {
		return sorry(text)
	}
	return &regret{exact: exact, form: "%s", args: []any{text}}
}

const (
	unknownTrouble = "something went wrong that herdctrl has no words for. Try again. If it stays, ask for help with the details"
	diskFull       = "this computer's disk is full. Make some room, and try again"
	tookTooLong    = "that took too long, so herdctrl stopped waiting. Try again"
	notOnline      = "herdctrl can't get through. Check your internet connection, and try again"
	unreadable     = "herdctrl.com gave an answer that herdctrl can't read. Try again in a few minutes"
)

var ofFault = map[check.Fault]string{
	check.Files:    "herdctrl can't use its own files on this computer. Try again. If it stays, ask for help with the details",
	check.Git:      "git could not do this here. Run git status in the project to see what is wrong",
	check.Silent:   "the server of this project gives no answer. Try again in a few minutes",
	check.GitHub:   "GitHub gave no answer that herdctrl can use. Try again in a few minutes",
	check.Site:     unreadable,
	check.Link:     "this computer could not be linked. Try again in a few minutes",
	check.SignIn:   "the sign-in did not finish. Try again",
	check.Start:    "the agent did not start. Open it once yourself, and try again",
	check.Terminal: "no terminal opened. Open one yourself, and run herdctrl tasks there",
	check.NotSent:  "the task was not sent. Try again",
	check.NotBack:  "the result was not sent. Try again",
	check.Run:      "the task ended with an error",
	check.Crash:    "something broke inside herdctrl. Look here whether it went through before you try again",
}

// inWords is an error as a person reads it.
func inWords(err error) string {
	if err == nil {
		return ""
	}
	if text := wordsOf(err); text != "" {
		return clean(text)
	}
	return unknownTrouble
}

// wordsOf is empty when nothing here knows the error.
func wordsOf(err error) string {
	switch e := err.(type) {
	case nil:
		return ""
	case *regret:
		args := slices.Clone(e.args)
		for i, arg := range args {
			if inner, ok := arg.(error); ok {
				text := inWords(inner)
				if strings.Contains(e.form, ". %w") || strings.Contains(e.form, "\n%w") {
					text = capital(text)
				}
				args[i] = text
			}
		}
		return fmt.Sprintf(e.form, args...)
	case refusal:
		return e.words()
	case trouble:
		if text := wordsOf(e.error); text != "" {
			return text
		}
		return ofFault[e.kind]
	case gitFailed:
		return e.words()
	case damaged:
		return e.words()
	case objection:
		return e.Error()
	case noAccess:
		return e.Error()
	case *exec.Error:
		if errors.Is(e, exec.ErrNotFound) || errors.Is(e, fs.ErrNotExist) {
			name := strings.TrimSuffix(filepath.Base(e.Name), ".exe")
			if name == "git" {
				return "git is not on this computer. Install it from git-scm.com, and open herdctrl again"
			}
			return name + " is not on this computer, or herdctrl can't find it. Install it, and open herdctrl again"
		}
	case *fs.PathError:
		return aboutFile(e.Path, e.Err)
	case *os.LinkError:
		return aboutFile(e.New, e.Err)
	}
	if many, ok := err.(interface{ Unwrap() []error }); ok {
		return together(many.Unwrap())
	}
	if text := system(err); text != "" {
		return text
	}
	if one := errors.Unwrap(err); one != nil {
		return wordsOf(one)
	}
	return ""
}

// together says each thing once. What nothing here knows is left out beside something that a person can read.
func together(all []error) string {
	var out []string
	for _, err := range all {
		if text := wordsOf(err); text != "" && !slices.ContainsFunc(out, func(had string) bool { return strings.Contains(had, text) }) {
			out = append(out, text)
		}
	}
	for i := range out {
		if i > 0 {
			out[i] = capital(out[i])
		}
		if i < len(out)-1 {
			out[i] = ended(out[i])
		}
	}
	return strings.Join(out, " ")
}

// ended is a whole sentence.
func ended(text string) string {
	if strings.HasSuffix(text, ".") || strings.HasSuffix(text, "?") || strings.HasSuffix(text, "!") {
		return text
	}
	return text + "."
}

func capital(text string) string {
	if strings.HasPrefix(text, "herdctrl") || strings.HasPrefix(text, "git ") { // They are names.
		return text
	}
	r, n := utf8.DecodeRuneInString(text)
	return string(unicode.ToUpper(r)) + text[n:]
}

func system(err error) string {
	var away net.Error
	switch {
	case runtime.GOOS == "windows" && (errors.Is(err, syscall.Errno(39)) || errors.Is(err, syscall.Errno(112))):
		return diskFull
	case errors.Is(err, syscall.ENOSPC), errors.Is(err, syscall.EDQUOT):
		return diskFull
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, os.ErrDeadlineExceeded):
		return tookTooLong
	case errors.As(err, &away):
		if away.Timeout() {
			return tookTooLong
		}
		return notOnline
	case errors.Is(err, fs.ErrPermission), errors.Is(err, syscall.EROFS):
		return "this computer does not let herdctrl open or change a file that it needs. Allow it, and try again"
	}
	return ""
}

// aboutFile names a file of the person, and says of herdctrl's own ones only that they are its own.
func aboutFile(path string, err error) string {
	home, _ := ownHome()
	rel, bad := filepath.Rel(home, path)
	mine := home != "" && bad == nil && filepath.IsLocal(rel)
	name := `"` + filepath.Base(path) + `"`
	switch {
	case errors.Is(err, fs.ErrPermission), errors.Is(err, syscall.EROFS):
		if mine {
			return "this computer does not let herdctrl use its own folder. Give yourself the right to read and write it, and try again"
		}
		return "this computer does not let herdctrl open or change " + name + ". Give yourself the right to it, and try again"
	case errors.Is(err, fs.ErrNotExist) && !mine:
		return name + " is not there any more. Put it back, or choose another one"
	}
	if text := system(err); text != "" {
		return text
	}
	if mine {
		return ofFault[check.Files]
	}
	return ""
}

// damaged is a file of herdctrl's own that it cannot understand.
type damaged struct {
	name string
	error
}

func (d damaged) Unwrap() error { return d.error }

func (d damaged) words() string {
	what := map[string]string{keyFile: "your key", peopleFile: "the list of your people", peersFile: "the list of your people", removedFile: "the list of your people",
		settingsFile: "your settings", gitHubFile: "who you are on GitHub", plansFile: "your plans", restsFile: "your plans", cloudFile: "the link with herdctrl.com",
		sharedFile: "what your computers share"}[d.name]
	switch filepath.Dir(d.name) {
	case invitesDir:
		what = "one of your invitations"
	case handoffsDir, takenDir:
		what = "one of your tasks"
	case loansDir:
		what = "what your teammates used"
	}
	if what == "" {
		what = "one of its own files"
	}
	return "herdctrl can't read " + what + ", because the file is damaged. It changed nothing. Bring the file back from a backup of this computer, or ask for help with the details"
}

// understand takes apart what herdctrl.com said. A proxy or a hotel's network can answer in its place.
func understand(answer []byte, into any) error {
	if err := json.Unmarshal(answer, into); err != nil {
		return as(check.Site, fmt.Errorf("herdctrl.com: %w", err))
	}
	return nil
}

// words is what the site itself said, or what its status means when it said nothing for people.
func (r refusal) words() string {
	switch {
	case r.text != "":
		return r.text
	case r.status == http.StatusTooManyRequests:
		return "herdctrl.com had too many questions from here. Wait a minute, and try again"
	case r.status >= 500:
		return "herdctrl.com does not work right now. Try again in a few minutes"
	}
	return "herdctrl.com gave an answer that herdctrl can't use. Try again, and update herdctrl if it stays"
}

func gitHubStatus(status int) string {
	if status == http.StatusForbidden || status == http.StatusTooManyRequests {
		return "GitHub had too many questions from here. Try again in an hour"
	}
	return "GitHub does not work right now. Try again in a few minutes"
}

var ghSays = []struct {
	said *regexp.Regexp
	text string
}{
	{regexp.MustCompile(`(?i)rate limit|HTTP 429`), gitHubStatus(http.StatusTooManyRequests)},
	{regexp.MustCompile(`HTTP 403`), "GitHub does not allow you this. Check there that you may push to the project"},
	{regexp.MustCompile(`HTTP 5`), gitHubStatus(http.StatusBadGateway)},
	{regexp.MustCompile(`(?i)error connecting|dial tcp|no such host|could not resolve|connection (refused|reset)|network is`), gitHubAway},
}

const gitHubAway = "GitHub can't be reached. Check your internet connection, and try again"

// ghFailed is what GitHub's own gh said.
func ghFailed(said string, err error) error {
	exact := fmt.Errorf("GitHub did not answer: %w %s", err, strings.TrimSpace(said))
	for _, s := range ghSays {
		if s.said.MatchString(said) {
			return sorryFor(exact, s.text)
		}
	}
	return exact
}

// gitFailed is what git said when it ended with an error.
type gitFailed struct {
	do, said string
	error
}

func (g gitFailed) Error() string {
	return fmt.Sprintf("git %s failed (%v)\n%s", g.do, g.error, g.said)
}

func (g gitFailed) Unwrap() error { return g.error }

// The first that fits counts, so what names a cause comes before what follows from it.
var gitSays = []struct {
	said *regexp.Regexp
	text string
}{
	{regexp.MustCompile(`(?i)no space left|disk quota exceeded`), diskFull},
	{regexp.MustCompile(`(?i)xcrun|xcode|command ?line tools`), "git does not work on this Mac yet. Run xcode-select --install in a terminal, and try again"},
	{regexp.MustCompile(`(?i)host key verification failed|remote host identification has changed`), "this computer does not know the server of this project, or the server is another one than before. Run git fetch in the project, and read what it says before you agree"},
	{regexp.MustCompile(`(?i)could not resolve|name or service not known|temporary failure in name|network is (unreachable|down)|no route to host|timed out|connection (refused|reset|closed)|(could not|couldn't|failed to|can't) connect|unexpected disconnect|early eof|requested url returned error: 5|remote end hung up`),
		"the server of this project can't be reached. Check your internet connection, and try again"},
	{regexp.MustCompile(`(?i)stale info|fetch first|non-fast-forward|cannot lock ref`), "this changed on the server of the project meanwhile. Look again"},
	{regexp.MustCompile(`(?i)hook declined|protected branch|remote rejected`), "the server of this project does not allow this. Ask whoever looks after the project whether a rule there stops herdctrl"},
	{regexp.MustCompile(`(?i)permission denied \(|authentication failed|could not read (username|password|from remote)|terminal prompts disabled|access denied|requested url returned error: 4|repository .*not found|does not appear to be a git repository|permission to .* denied|not allowed to push|write access`),
		"git can't open the server of this project from here. Check that the project is still there and that you may push to it: run git fetch in its folder"},
	{regexp.MustCompile(`not a git repository`), "this is not a git checkout of a project"},
	{regexp.MustCompile(`(?i)dubious ownership`), "git does not trust the folder of this project, because it belongs to another user of this computer. Run git status in it, and git says how to allow it"},
	{regexp.MustCompile(`(?i)\.lock'?: file exists|another git process`), "another git is at work in this project. Try again when it is done"},
	{regexp.MustCompile(`(?i)unknown (option|switch)|unrecognized argument|is not a git command|^usage: git|invalid option|unsupported`), "your git is too old for herdctrl. Update git, and try again"},
	{regexp.MustCompile(`(?i)permission denied|read-only file system|insufficient permission|unable to (write|create)|operation not permitted`), "git may not open or change the files of this project. Give yourself the right to its folder, and try again"},
	{regexp.MustCompile(`(?i)corrupt|bad object|loose object|missing blob|unable to read|not a valid object|index file`), "git finds something damaged in this project. Run git fsck in its folder to see what"},
}

func (g gitFailed) words() string {
	for _, s := range gitSays {
		if s.said.MatchString(g.said) {
			return s.text
		}
	}
	return wordsOf(g.error)
}

// mostDetails is how many errors detailsFile keeps, and each is there once in detailsAgain.
const (
	mostDetails  = 20
	detailsAgain = time.Hour
)

type detail struct {
	At   time.Time
	Text string
}

var detailing sync.Mutex

// explain is an error in words. The exact text stays in home, when a person reads something else.
func explain(home string, err error) string {
	text := inWords(err)
	if exact := exactly(home, err); exact != "" {
		keepDetail(home, exact)
	}
	return text
}

var inAddress = regexp.MustCompile(`://[^/@\s]+@`)

// exactly is an error without words, and without anything that opens something. It is empty when the person reads all of it.
func exactly(home string, err error) string {
	if err == nil || clean(err.Error()) == inWords(err) {
		return ""
	}
	text := redact(inAddress.ReplaceAllString(strings.TrimSpace(clean(err.Error())), "://"))
	if home != "" {
		a := &app{home: home, me: &identity{}}
		key, _ := os.ReadFile(filepath.Join(home, keyFile))
		a.me.seed, _ = base64.StdEncoding.DecodeString(string(key))
		_ = a.read(peersFile, &a.peers)
		text = hideMine(text, a.mine())
	}
	if user, bad := os.UserHomeDir(); bad == nil && len(user) > 1 {
		text = strings.ReplaceAll(text, user, "~")
	}
	return shorten(text, 2000)
}

func readDetails(home string) (all []detail) {
	data, _ := os.ReadFile(filepath.Join(home, detailsFile))
	for line := range bytes.Lines(data) {
		var d detail
		if json.Unmarshal(line, &d) == nil && d.Text != "" {
			all = append(all, d)
		}
	}
	return all
}

// keepDetail fails nothing, because it is only for asking for help.
func keepDetail(home, exact string) {
	if home == "" || !exists(home) {
		return
	}
	detailing.Lock()
	defer detailing.Unlock()
	all, now := readDetails(home), time.Now()
	if i := slices.IndexFunc(all, func(d detail) bool { return d.Text == exact }); i >= 0 {
		if since := now.Sub(all[i].At); since >= 0 && since < detailsAgain {
			return
		}
		all = slices.Delete(all, i, i+1)
	}
	all = append(all, detail{now, exact})
	var out bytes.Buffer
	for _, d := range all[max(0, len(all)-mostDetails):] {
		_ = json.NewEncoder(&out).Encode(d)
	}
	_ = writeFile(filepath.Join(home, detailsFile), out.Bytes())
}

// about herdctrl begins each text that a person copies.
func detailsOf(all ...detail) string {
	if len(all) == 0 {
		return ""
	}
	out := []string{fmt.Sprintf("herdctrl %s, %s %s", version, runtime.GOOS, runtime.GOARCH)}
	for _, d := range all {
		out = append(out, d.At.UTC().Format("2006-01-02 15:04 UTC")+"  "+d.Text)
	}
	return strings.Join(out, "\n")
}

func (a *app) printDetails() error {
	if text := detailsOf(readDetails(a.home)...); text != "" {
		fmt.Println(text)
	} else {
		fmt.Println("Nothing went wrong here lately.")
	}
	return nil
}
