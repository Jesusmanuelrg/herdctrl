package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Rule is what I offer one person.
type Rule struct {
	Offer   string  // "ask", "start" to start their tasks without me, or "never"
	Percent float64 // of one agent's week
	Per     string  // "week" or "day"
	When    string  // "any", "weekends" or "last-day"
	Skip    bool    // my tasks do not go to this person by themselves
}

// Settings apply to everyone.
type Settings struct {
	Name      string
	Order     []string           // my plans in the order to use them, such as "claude", "claude2" and "codex"
	Met       []string           // the agents that herdctrl knew when Order was chosen, so that a new one can join it
	Lend      map[string]float64 // per plan, the most of its week that all teammates together may use, in percent
	WhenOut   string             // "ask" or "send"
	WhenLimit string             // which limit sends a task by itself: "week", or "any" for the five hours too
	WhenBack  string             // when a result comes back: "ask", or "put" to put it in my files
	WhenReset string             // "ask" or "continue"
	AskUpdate bool               // a new version of herdctrl waits until I say so
	OwnFirst  bool               // when one of my agents runs out, another of mine goes on before a teammate is asked
	Awake     bool               // keep this computer awake while it is plugged in
	Tell      bool               // tell the site which kinds of errors happen here, see trouble.go
	Projects  []string
	Groups    []Group  // my own labels for people
	Own       []string // projects with their own people, which do not take those of their owner
	Follow    []string // owners whose projects are added when I first use them, or "*" for every owner
	Skipped   []string // checkouts that Follow leaves out, because I removed them
	Mine      []string // owners that are me and not an organization
	Never     []string // Claude models that a teammate's task never uses
}

// Group is a label for people, such as Friends. Its people work with me in its places.
type Group struct {
	Name           string
	People, Places []string
}

var claudeModels = []string{"opus", "sonnet", "haiku", "fable"} // in the order a teammate's task tries them

var agentNames = []string{"claude", "codex", "gravity", "muse"}

// Loan records what one borrowed task used. The take that runs the task writes it, and changeLoans when a key changes.
type Loan struct {
	Task, Person, Agent string
	Account             string `json:",omitempty"` // whose login it was, as only my computers can tell. Empty when nobody could
	Began, Resets       time.Time
	Used                float64
	there               bool // another computer of mine lent it
}

// of says whether a loan is from the account that this usage is of. Two plans here are two accounts. When the login of a loan
// from another computer of mine is not known, it counts for each account of its agent.
func (l Loan) of(u Usage) bool {
	switch {
	case l.Account != "" && u.account != "":
		return l.Account == u.account
	case l.there || u.there:
		return agentOf(l.Agent) == agentOf(u.Agent)
	}
	return l.Agent == u.Agent
}

// account names whose login a plan has, in a way that only my computers understand. It is empty when its agent does not say.
func (a *app) account(plan string) string {
	login := a.plans[plan].Login
	if login == "" {
		return ""
	}
	mac := hmac.New(sha256.New, a.me.seed)
	mac.Write([]byte(agentOf(plan) + "\n" + login))
	return hex.EncodeToString(mac.Sum(nil))
}

func (a *app) whoseUsage(plan string, u Usage) Usage {
	u.Agent, u.account = plan, a.account(plan)
	return u
}

func (r Rule) filled() Rule {
	if r.Offer == "" {
		r.Offer = "ask"
	}
	if r.Percent == 0 {
		r.Percent = 10
	}
	if r.Per == "" {
		r.Per = "week"
	}
	if r.When == "" {
		r.When = "any"
	}
	return r
}

func (r Rule) valid() bool {
	return r.Percent >= 1 && r.Percent <= 100 && chosen(r.knobs())
}

var plainLetters = strings.NewReplacer("á", "a", "à", "a", "â", "a", "ä", "a", "ã", "a", "å", "a", "é", "e", "è", "e", "ê", "e", "ë", "e",
	"í", "i", "ì", "i", "î", "i", "ï", "i", "ó", "o", "ò", "o", "ô", "o", "ö", "o", "õ", "o", "ø", "o", "ú", "u", "ù", "u", "û", "u", "ü", "u",
	"ñ", "n", "ç", "c", "Á", "A", "É", "E", "Í", "I", "Ó", "O", "Ö", "O", "Ø", "O", "Ú", "U", "Ü", "U", "Å", "A", "Ç", "C", "Ñ", "N")

// firstName is what teammates call the person until they choose a name: the first word of their name in git,
// or their account on this computer when that word has letters a name here cannot have.
func firstName(gitName, account string) string {
	if words := strings.Fields(plainLetters.Replace(gitName)); len(words) > 0 && personName.MatchString(words[0]) {
		return words[0]
	}
	return regexp.MustCompile(`[^A-Za-z0-9._-]`).ReplaceAllString(account, "")
}

func defaults() Settings {
	gitName, _ := exec.Command("git", "config", "--global", "user.name").Output()
	name := firstName(string(gitName), os.Getenv("USER"))
	return Settings{Name: name, WhenOut: "ask", WhenReset: "ask", Tell: tellUsual}.filled()
}

func (s Settings) filled() Settings {
	if len(s.Order) == 0 {
		s.Order = slices.Clone(agentNames)
	}
	lend := map[string]float64{}
	for _, name := range agentNames {
		if lends(name) {
			lend[name] = about(name).lendUsual
		}
	}
	for name, percent := range s.Lend {
		lend[name] = percent
	}
	for _, name := range s.Order {
		if _, ok := lend[name]; !ok && !first(name) {
			lend[name] = lend[agentOf(name)]
		}
	}
	s.Lend = lend
	if s.WhenLimit == "" {
		s.WhenLimit = "week"
	}
	if s.WhenBack == "" {
		s.WhenBack = "ask"
	}
	if s.Never == nil { // An empty list means that every model is fine.
		s.Never = []string{"fable"}
	}
	return s
}

// meets puts the agents that herdctrl learned since I chose my order at its end. One that I left out stays out.
func (s Settings) meets() Settings {
	if s.Met == nil {
		s.Met = []string{"claude", "codex", "gravity"} // what it knew before it kept count
	}
	for _, name := range agentNames {
		if !slices.Contains(s.Met, name) && !slices.Contains(s.Order, name) {
			s.Order = append(slices.Clip(s.Order), name)
		}
	}
	s.Met = slices.Clone(agentNames)
	return s
}

func (s Settings) check() error {
	seen := map[string]bool{}
	for _, name := range s.Order {
		if !isPlan(name) || seen[name] {
			return sorry("the order lists claude, codex, gravity and muse, each once")
		}
		seen[name] = true
	}
	for name, percent := range s.Lend {
		ok := isPlan(name)
		if ok && !lends(name) {
			return neverLends(name)
		}
		if !ok || percent < 0 || percent > 100 {
			return sorry("what you lend of each agent is a percent from 0 to 100")
		}
	}
	names := map[string]bool{}
	for _, g := range s.Groups {
		if name := strings.TrimSpace(clean(g.Name)); name == "" || name != g.Name || len(name) > 40 || names[strings.ToLower(name)] {
			return sorry("give each group a short name of its own")
		}
		names[strings.ToLower(g.Name)] = true
		for _, place := range g.Places {
			if known, err := parsePlace(place); err != nil || known != place {
				return sorryf("%q is not a place", place)
			}
		}
	}
	for _, model := range s.Never {
		if !slices.Contains(claudeModels, model) {
			return sorryf("herdctrl knows no Claude model %q", model)
		}
	}
	if !personName.MatchString(s.Name) || len(s.Order) == 0 || !chosen(s.knobs()) {
		return sorry("use a name with letters, digits, dots, dashes or underscores, and choose each setting")
	}
	return nil
}

// sends says whether a session that stopped this way goes to a teammate by itself. A five-hour limit that resets
// soon is not worth it.
func (s Settings) sends(stop Stop, now time.Time) bool {
	return s.WhenOut == "send" && (stop.Weekly || s.WhenLimit == "any" && stop.Resets.Sub(now) > time.Hour)
}

// lenders are my agents that may run a teammate's task, in my order.
func (a *app) lenders() []string {
	return slices.DeleteFunc(slices.Clone(a.settings.Order), func(name string) bool { return !lends(name) || a.site.Machine && !signsIn(name) })
}

// claudeModel is the model a teammate's task runs on: the one it began with, else the first I allow. When it is
// empty, my usual one does.
func (s Settings) claudeModel(began string) (string, error) {
	if slices.Contains(claudeModels, began) && !slices.Contains(s.Never, began) {
		return began, nil
	}
	if len(s.Never) == 0 {
		return "", nil
	}
	for _, model := range claudeModels {
		if !slices.Contains(s.Never, model) {
			return model, nil
		}
	}
	return "", sorry("you let teammates use no Claude model")
}

// allowance is how much of my week this person may still use now, in percent. When it is zero, why says so.
// Without a reading of my own usage, the rule and what was lent before still count.
func allowance(p Person, s Settings, u Usage, loans []Loan, now time.Time) (left float64, why string) {
	var theirs, all float64
	day := now.Local().Format(time.DateOnly)
	for _, l := range loans {
		if !l.of(u) || !l.Resets.After(now) {
			continue
		}
		all += l.Used
		if l.Person == p.Key && (p.Rule.Per == "week" || l.Began.Local().Format(time.DateOnly) == day) {
			theirs += l.Used
		}
	}
	_, noModel := s.claudeModel("")
	weekday := now.Local().Weekday()
	lend := s.Lend[u.Agent]
	switch {
	case agentOf(u.Agent) == "claude" && noModel != nil:
		return 0, inWords(noModel)
	case p.Rule.Offer == "never":
		return 0, "you chose never for " + p.Name
	case p.Rule.When == "weekends" && weekday != time.Saturday && weekday != time.Sunday:
		return 0, "you help " + p.Name + " only on weekends"
	case p.Rule.When == "last-day" && (u.Resets.IsZero() || u.Resets.Sub(now) > 24*time.Hour):
		return 0, "you help " + p.Name + " only on the last day before your reset"
	case theirs >= p.Rule.Percent:
		return 0, fmt.Sprintf("%s has used the %g%% you offer per %s", p.Name, p.Rule.Percent, p.Rule.Per)
	case lend == 0:
		return 0, "you lend none of your " + title(u.Agent) + " week"
	case all >= lend:
		return 0, fmt.Sprintf("you have lent the %g%% of your %s week that you allow", lend, title(u.Agent))
	case u.Percent >= 100:
		return 0, "your own week is used up"
	}
	return min(p.Rule.Percent-theirs, lend-all, 100-u.Percent), ""
}

// room is how much of a plan this person may still use for a task in a project, or why nothing. Barred says that it is because
// the plan may not work there at all.
func (a *app) room(p Person, plan, project string, u Usage, loans []Loan, now time.Time) (left float64, why string, barred bool) {
	if _, no := a.barred(plan, project, true); no != "" {
		return 0, no, true
	}
	left, why = allowance(p, a.settings, a.whoseUsage(plan, u), loans, now)
	return left, why, false
}

// loans are those of all my computers.
func (a *app) loans() ([]Loan, error) {
	all, err := readAll[Loan](a, loansDir)
	if err != nil {
		return nil, err
	}
	knows, err := a.knows()
	for computer, loans := range knows.Note.Lent {
		for _, l := range loans {
			if l.there = true; computer != knows.Computer {
				all = append(all, l)
			}
		}
	}
	return all, err
}

// changeLoans gives each loan to change, and writes down those that it says it changed.
func (a *app) changeLoans(change func(*Loan) bool) error {
	files, _ := filepath.Glob(filepath.Join(a.home, loansDir, "*.json"))
	for _, file := range files {
		name := filepath.Join(loansDir, filepath.Base(file))
		var l Loan
		if err := a.read(name, &l); err != nil {
			return err
		}
		if change(&l) {
			if err := a.write(name, l); err != nil {
				return err
			}
		}
	}
	return nil
}

// moveLoans keeps what a person used when they get a new key.
func (a *app) moveLoans(from, to string) error {
	return a.changeLoans(func(l *Loan) bool {
		if l.Person != from {
			return false
		}
		l.Person = to
		return true
	})
}
