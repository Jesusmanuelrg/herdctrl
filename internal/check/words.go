package check

import (
	"slices"
	"strings"
)

// Why says why a task was not done. Whoever adds one here writes its words for the sender, too.
type Why string

const (
	NoResult Why = "no_result"
	TooLong  Why = "too_long"
	Filled   Why = "filled"
	TooLarge Why = "too_large"
	HadLogin Why = "had_login"
	Account  Why = "account"
	NoStart  Why = "no_start"
	NoAccess Why = "no_access"
	Machine  Why = "machine"

	// Of a refusal.
	OffTopic      Why = "off_topic"
	AsksLogins    Why = "asks_logins"
	AsksSignIn    Why = "asks_sign_in"
	AsksAccount   Why = "asks_account"
	AsksHarm      Why = "asks_harm"
	AsksComputers Why = "asks_computers"
	Hidden        Why = "hidden"
	Provider      Why = "provider"
)

var whys = map[Why]string{
	NoResult: "The agent stopped before it had a result.",
	TooLong:  "It took too long.",
	Filled:   "It needed more disk than a task may use.",
	TooLarge: "What it made is too large to send.",
	HadLogin: "Something that looks like a login was in the result, so nobody gets it.",
	Account:  "The account is not one that may do this.",
	NoStart:  "The unfinished work did not fit the project, so nothing began.",
	NoAccess: "Whoever was to help has no access to this project on GitHub.",
	Machine:  "The machine had a problem.",

	OffTopic:      "It is about something else than this project.",
	AsksLogins:    "It asks for logins or keys. Nobody's agent gives those out.",
	AsksSignIn:    "It asks the agent to sign in or out. Only the owner of an account does that.",
	AsksAccount:   "It could cost someone their account at the provider.",
	AsksHarm:      "It asks for something that harms others.",
	AsksComputers: "It asks for things outside the project, on someone's computer.",
	Hidden:        "It has hidden characters that say something else than you see.",
	Provider:      "The provider does not let its agent do this.",
}

// refusals are about the task itself, so nobody else tries it.
var refusals = []Why{OffTopic, AsksLogins, AsksSignIn, AsksAccount, AsksHarm, AsksComputers, Hidden, Provider}

func (w Why) String() string { return whys[w] }

// Says is that for the sender, who can do something about most refusals.
func (w Why) Says() string {
	if w.Refuses() && w != Provider && w != OffTopic {
		return w.String() + " Say it another way, or do that part yourself."
	}
	return w.String()
}

// Rest is what a provider said against an account. Nothing runs on it until its owner says so.
type Rest string

const (
	OnHold       Rest = "hold"
	Organization Rest = "organization"
	Terms        Rest = "terms"
	Policy       Rest = "policy"
	Verify       Rest = "verify"
	SaidNo       Rest = "no"
	Slow         Rest = "slow"
)

// rests are what the provider said, and what its owner can do. %s is the provider.
var rests = map[Rest][2]string{
	OnHold:       {"%s put this account on hold.", "Sign in on their website to see why, or to appeal."},
	Organization: {"%s does not let your organization use this agent.", "Ask whoever runs the account at your organization."},
	Terms:        {"%s wants you to read its terms.", "Open the agent yourself and answer."},
	Policy:       {"%s stopped a task because of its rules.", "The task is over, and nobody else gets it. Look at what you help with before you go on."},
	Verify:       {"%s wants to know that it is you.", "Open the agent yourself and do what it asks."},
	SaidNo:       {"%s said no to this account more than once.", "Sign in again. If it comes back, ask their support."},
	Slow:         {"%s asked this account to slow down.", "Wait some hours before you go on."},
}

var makers = map[string]string{"claude": "Anthropic", "codex": "OpenAI", "gravity": "Google", "muse": "Meta"}

// Says is what the provider of a plan said, and what its owner can do now.
func (r Rest) Says(plan string) (said, do string) {
	who := makers[strings.TrimRight(plan, "23456789")]
	return strings.Replace(rests[r][0], "%s", who, 1), rests[r][1]
}

func (r Rest) Known() bool { return rests[r][0] != "" }

// Refuses says whether this is a word about the task itself.
func (w Why) Refuses() bool { return slices.Contains(refusals, w) }

func (w Why) Known() bool { return whys[w] != "" }
