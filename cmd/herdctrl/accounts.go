package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"herdctrl/internal/pact"
)

// I can have several plans of one agent, such as my own Claude and the one that my company pays. The first one is where the
// agent itself keeps it. Each other one has a folder of its own here, and the agent signs in there by itself, so herdctrl
// never sees a login.

const (
	personal = "personal"
	work     = "work"
	unsaid   = "Say first whose it is"
)

// Plan is what I know about one of my plans. Its name is the agent's, with a number from the second one on.
type Plan struct {
	Tier  string // as the agent calls it, such as "Max 20x"
	Kind  string // personal, work, or empty while nobody can tell
	Org   string // the owner on GitHub that pays for it, only with work
	Label string // my own word for it
	Said  bool   // I said whose it is
	Held  bool   // the login itself or the company says whose it is, so I cannot make it mine
	Login string // a digest of whose login this is, to see when it is another one
}

var (
	labelOK = regexp.MustCompile(`^[^@\n]{0,40}$`)
)

func agentOf(plan string) string { return strings.TrimRight(plan, "23456789") }

func first(plan string) bool { return agentOf(plan) == plan }

// planFolder is where an agent keeps the settings, sessions and login of a plan.
func planFolder(plan string) string {
	if !first(plan) {
		home, err := herdctrlHome()
		if err != nil {
			home = os.DevNull // Then nothing is found there.
		}
		return filepath.Join(home, plansDir, plan)
	}
	return about(plan).folder()
}

// planEnv makes an agent use one plan. The first one stays as I set it up, because even naming its folder changes where
// Claude Code looks. A key in the environment would win from the login in the folder of another one.
func planEnv(plan string, env []string) []string {
	if first(plan) {
		return env
	}
	env = slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		return slices.ContainsFunc(about(plan).login, func(k string) bool { return strings.HasPrefix(kv, k) })
	})
	return append(env, about(plan).variables[0]+"="+planFolder(plan))
}

func readPlans(home string) (map[string]Plan, error) {
	a, plans := &app{home: home}, map[string]Plan{}
	return plans, a.read(plansFile, &plans)
}

// planNames are my plans on this computer, whether their agent is installed or not.
func planNames() (out []string) {
	plans := map[string]Plan{}
	if home, err := herdctrlHome(); err == nil {
		plans, _ = readPlans(home)
	}
	for _, name := range agentNames {
		out = append(out, name)
		for n := '2'; n <= '9'; n++ {
			if _, ok := plans[name+string(n)]; ok {
				out = append(out, name+string(n))
			}
		}
	}
	return out
}

var bought = map[string]string{"team": "Team", "enterprise": "Enterprise", "edu": "Edu", "education": "Edu"}

// tier reads the name that an agent gives its plan.
func tier(agent, id string) (name, kind string) {
	id = strings.ToLower(id)
	if name, ok := pact.Tiers[agent+" "+id]; ok {
		return name, personal
	}
	if id == "" || id == "unknown" {
		return "", ""
	}
	if agent == "codex" && id == "team" {
		return "Business", work
	}
	return cmp.Or(bought[id], "Business"), work
}

// theirs says whether only a company, a team or a school buys such a plan.
func theirs(tier string) bool {
	return tier != "" && !slices.Contains(slices.Collect(maps.Values(pact.Tiers)), tier)
}

var maxSize = regexp.MustCompile(`max_(?:5|20)x`)

// signedOut asks the agent itself, and only a clear answer counts. It comes after the usage could not be read, with u.
func (g agent) signedOut(u error) bool {
	kind := about(g.name)
	if kind.status == nil {
		return kind.out != nil && kind.out(nil, u)
	}
	ctx, stop := context.WithTimeout(context.Background(), 20*time.Second)
	defer stop()
	return kind.out(g.command(ctx, kind.status...).Output())
}

func codexOut(_ []byte, err error) bool {
	var no *exec.ExitError
	return errors.As(err, &no) && no.ExitCode() == 1
}

func claudeOut(said []byte, _ error) bool {
	var who struct{ LoggedIn *bool }
	return json.Unmarshal(said, &who) == nil && who.LoggedIn != nil && !*who.LoggedIn
}

// whose asks an agent which plan it has, and who pays for it.
func (g agent) whose(u Usage) (p Plan, org string) {
	if ask := about(g.name).whose; ask != nil {
		return ask(g, u)
	}
	return Plan{Kind: personal}, ""
}

func codexWhose(_ agent, u Usage) (p Plan, org string) {
	p.Tier, p.Kind = tier("codex", u.tier)
	return p, ""
}

// claudeWhose also gives the name of the organization that pays, which for one person's plan can hold their email, so it is
// only used with a plan that is not one person's.
func claudeWhose(g agent, _ Usage) (p Plan, org string) {
	var who struct { // This is what claude auth status answers.
		LoggedIn                                   bool
		SubscriptionType, PlanTier, OrgID, OrgName string
	}
	ctx, stop := context.WithTimeout(context.Background(), 20*time.Second)
	defer stop()
	out, _ := g.command(ctx, about(g.name).status...).Output()
	_ = json.Unmarshal(out, &who)
	var file struct { // An older Claude Code says less, and its own file can fill that in.
		OauthAccount struct{ OrganizationUUID, OrganizationName, OrganizationType, OrganizationRateLimitTier string }
	}
	at := filepath.Join(planFolder(g.name), ".claude.json")
	if first(g.name) && os.Getenv("CLAUDE_CONFIG_DIR") == "" {
		at = filepath.Join(userHome(), ".claude.json")
	}
	data, _ := os.ReadFile(at)
	_ = json.Unmarshal(data, &file)
	in := file.OauthAccount
	if who.OrgID != "" && who.OrgID != in.OrganizationUUID { // The file is from another login.
		in.OrganizationName, in.OrganizationType, in.OrganizationRateLimitTier = "", "", ""
	}
	p.Tier, p.Kind = tier("claude", cmp.Or(who.SubscriptionType, strings.TrimPrefix(in.OrganizationType, "claude_")))
	if size := maxSize.FindString(who.PlanTier + " " + in.OrganizationRateLimitTier); p.Tier == "Max" && size != "" {
		p.Tier, _ = tier("claude", size)
	}
	if id := cmp.Or(who.OrgID, in.OrganizationUUID); id != "" {
		p.Login = digest([]byte("herdctrl plan\n" + id))
	}
	if p.Kind == work {
		org = cmp.Or(who.OrgName, in.OrganizationName)
	}
	return p, org
}

var (
	notInName = regexp.MustCompile(`[^a-z0-9]+`)
	legalForm = regexp.MustCompile(`(?:[ ,.]+(?:inc|llc|ltd|gmbh|bv|b\.v|sl|s\.l|sa|s\.a|ag|co|corp))+\.?$`)
)

// sameOrg says whether an agent's name for a company and an owner on GitHub are the same one, such as "Fernly, Inc." and
// fernly.
func sameOrg(name, owner string) bool {
	plain := func(s string) string {
		s = strings.ToLower(plainLetters.Replace(strings.TrimSpace(s)))
		return notInName.ReplaceAllString(legalForm.ReplaceAllString(s, ""), "")
	}
	return !strings.Contains(name, "@") && plain(name) != "" && plain(name) == plain(owner)
}

// met is what a plan becomes when its agent says found about it. What I said stays as long as it is the same login.
func (had Plan) met(found Plan, org string, owners []string) Plan {
	if found.Kind == "" && found.Tier == "" { // It gave no answer.
		return had
	}
	now := had
	now.Tier = found.Tier
	if had.Login != found.Login || had.Kind != "" && had.Tier != found.Tier && had.Kind != found.Kind {
		now = Plan{Tier: found.Tier, Label: had.Label, Login: found.Login}
	}
	if !now.Said && !now.Held {
		now.Kind = found.Kind
	}
	if now.Kind == work {
		for _, owner := range owners {
			if sameOrg(org, owner) {
				now.Org, now.Held, now.Said = owner, true, false
			}
		}
	}
	return now
}

// learn writes down what the agents said about my plans.
func (a *app) learn(found map[string]Plan, orgs map[string]string) error {
	owners := []string{}
	for _, f := range a.firms() {
		owners = append(owners, f.Org)
	}
	for _, path := range a.settings.Projects {
		if r, err := a.checkout(path); err == nil && r.project().Host == onGitHub {
			owners = append(owners, strings.ToLower(r.project().Owner))
		}
	}
	return a.setPlans(func(plans map[string]Plan) error {
		for name, p := range found {
			if had, ok := plans[name]; ok || first(name) { // It may be gone by now.
				plans[name] = had.met(p, orgs[name], owners)
			}
		}
		return nil
	})
}

// setPlans changes what is known about my plans, one herdctrl at a time.
func (a *app) setPlans(change func(map[string]Plan) error) error {
	done, err := a.change()
	if err != nil {
		return err
	}
	defer done()
	had, _ := json.Marshal(a.plans)
	if err := change(a.plans); err != nil {
		return err
	}
	if now, _ := json.Marshal(a.plans); string(now) == string(had) {
		return nil
	}
	return a.write(plansFile, a.plans)
}

// sayWhose is me saying who pays for a plan. With no owner it is me.
func (a *app) sayWhose(name, org, label string) error {
	org, label = strings.ToLower(strings.TrimSpace(org)), strings.TrimSpace(clean(label))
	if !labelOK.MatchString(label) || len([]rune(label)) > 40 {
		return sorry("use a short name of at most 40 characters, and no email")
	}
	if org != "" && !gitHubName.MatchString(org) {
		return sorry("write the company as it is called on GitHub, such as acme")
	}
	if !isPlan(name) || !signsIn(name) {
		return sorryf("%q is not a plan of yours", name)
	}
	return a.setPlans(func(plans map[string]Plan) error {
		p, ok := plans[name]
		if !ok && !first(name) {
			return sorryf("%q is not a plan of yours", name)
		}
		if p.Held && org != p.Org || org == "" && slices.Contains([]string{"Enterprise", "Edu"}, p.Tier) {
			return sorryf("%s pays for this %s, so it stays theirs", cmp.Or(called(p.Org), "Someone else"), title(name))
		}
		p.Kind, p.Org, p.Label, p.Said = personal, "", label, true
		if org != "" {
			p.Kind, p.Org = work, org
			if f, ok := a.firm(org); ok && f.told && theirs(p.Tier) { // The company claims it from now on.
				p.Held = true
			}
		}
		plans[name] = p
		return nil
	})
}

// called is how a company reads in a sentence.
func called(org string) string {
	for i, r := range org {
		return string(unicode.ToUpper(r)) + org[i+len(string(r)):]
	}
	return ""
}

// Firm is a company that I work for, with what it lets me do. The cloud tells the rules. While it cannot, the last ones that
// it told count, and for a company that it never told about, the strictest.
type Firm struct {
	Org                  string
	Admin                bool
	Personal             bool    // my own plans and my friends may work on its projects
	Outside, OutsideLeft float64 // percent of a week that its plans may do for my own projects
	Agents               []string
	People               []string // on GitHub
	told                 bool
}

// firms are the companies of the cloud, and those that pay for a plan here.
func (a *app) firms() []Firm {
	var out []Firm
	for _, f := range a.site.Companies {
		if f.Org = strings.ToLower(f.Org); f.Org != "" {
			f.told = true
			out = append(out, f)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(a.plans)) {
		if p := a.plans[name]; p.Kind == work && p.Org != "" && !slices.ContainsFunc(out, func(f Firm) bool { return f.Org == p.Org }) {
			out = append(out, Firm{Org: p.Org})
		}
	}
	return out
}

func (a *app) firm(org string) (Firm, bool) {
	for _, f := range a.firms() {
		if org != "" && f.Org == strings.ToLower(org) {
			return f, true
		}
	}
	return Firm{}, false
}

// ownerOf is who a project belongs to on GitHub.
func ownerOf(project string) string {
	at, ok := strings.CutPrefix(strings.ToLower(project), onGitHub+"/")
	owner, _, _ := strings.Cut(at, "/")
	if !ok {
		return ""
	}
	return owner
}

// barred says why a plan may not work in a project, and who says so. It is empty when it may. With lend, the work is a
// teammate's.
func (a *app) barred(name, project string, lend bool) (by, why string) {
	if rests := a.against(name); rests != "" {
		said, _ := rests.Says(name)
		return "", strings.TrimSuffix(said, ".")
	}
	if a.site.Machine { // The site chose the plan, and holds to the same rules.
		return "", ""
	}
	p := a.plans[name]
	if !signsIn(name) {
		p.Kind = personal
	}
	firm, company := a.firm(ownerOf(project))
	payer, _ := a.firm(p.Org)
	switch {
	case p.Kind == "" || p.Kind == work && p.Org == "":
		return "", unsaid
	case p.Kind == work && len(payer.Agents) > 0 && !slices.Contains(payer.Agents, agentOf(name)):
		return p.Org, called(p.Org) + " doesn't let you use " + about(name).title
	case p.Kind == work && company && p.Org == firm.Org:
		return "", ""
	case p.Kind == work && (company || lend || payer.Outside <= 0):
		return p.Org, called(p.Org) + " keeps it for its own projects"
	case p.Kind == work && payer.OutsideLeft <= 0:
		return p.Org, "You used what " + called(p.Org) + " lets it do for your own projects"
	case p.Kind == personal && company && !firm.Personal:
		return firm.Org, called(firm.Org) + " doesn't allow personal plans on its projects"
	}
	return "", ""
}

// friendBarred says why someone may not help in a project of a company.
func (a *app) friendBarred(p Person, project string) string {
	firm, company := a.firm(ownerOf(project))
	if !company || !firm.told || firm.Personal || slices.ContainsFunc(firm.People, func(login string) bool {
		return p.GitHub.Login != "" && strings.EqualFold(login, p.GitHub.Login)
	}) {
		return ""
	}
	return fmt.Sprintf("%s's code stays at %s, and %s isn't there", called(firm.Org), called(firm.Org), p.Name)
}

// turns are my plans that may work in a project, in the order in which they do: in mine the ones that I pay for first, and
// in a company's the ones that it pays for.
func (a *app) turns(project string, lend bool) []string {
	names := a.settings.Order
	if lend || a.site.Machine { // Neither do the others run on a cloud machine.
		names = a.lenders()
	}
	if a.site.Machine {
		return names
	}
	names = slices.DeleteFunc(slices.Clone(names), func(name string) bool {
		_, why := a.barred(name, project, lend)
		return why != ""
	})
	_, company := a.firm(ownerOf(project))
	later := func(name string) int {
		if (a.plans[name].Kind == work) != company {
			return 1
		}
		return 0
	}
	slices.SortStableFunc(names, func(x, y string) int { return later(x) - later(y) })
	return names
}

// Use is what happens with one plan in a project, for the person to read.
type Use struct {
	Agent string
	Why   string
	By    string // the company that says no
	No    bool
}

// uses are all my plans that are here, first those that work in this project, in their order.
func (a *app) uses(project string, have []string) (out []Use) {
	turns := slices.DeleteFunc(a.turns(project, false), func(name string) bool { return !slices.Contains(have, name) })
	for i, name := range turns {
		why := "Yours"
		if p := a.plans[name]; p.Kind == work {
			why = called(p.Org) + "'s"
			payer, _ := a.firm(p.Org)
			if f, _ := a.firm(ownerOf(project)); f.Org != p.Org {
				why = fmt.Sprintf("%s's, %g%% of a week left for your own projects", called(p.Org), payer.OutsideLeft)
			}
		}
		if i > 0 && a.settings.OwnFirst {
			why += ", when " + a.shown(turns[i-1]) + " runs out"
		}
		out = append(out, Use{Agent: name, Why: why})
	}
	for _, name := range a.settings.Order {
		if by, why := a.barred(name, project, false); why != "" && slices.Contains(have, name) {
			out = append(out, Use{name, why, by, true})
		}
	}
	return out
}

// shown is how I know a plan: by its agent and what I bought.
func (a *app) shown(name string) string {
	p := a.plans[name]
	out := about(name).title
	if p.Tier != "" {
		out += " " + p.Tier
	}
	for other, o := range a.plans { // Two of the same would read as one.
		if other < name && agentOf(other) == agentOf(name) && o.Tier == p.Tier {
			return out + " " + strings.TrimPrefix(name, agentOf(name))
		}
	}
	return out
}
