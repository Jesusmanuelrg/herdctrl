package check

import "slices"

// Fault is a kind of trouble in the app. When its person allows it, herdctrl tells the site only which kind it was. The words
// here are all that it can say, and the site refuses every other one.
type Fault string

const (
	Files    Fault = "files"    // herdctrl's own files cannot be read or written
	Usage    Fault = "usage"    // an agent does not say how much of its plan is used
	Git      Fault = "git"      // git failed
	Silent   Fault = "silent"   // git gave no answer in time
	GitHub   Fault = "github"   // GitHub, or its program gh, did not answer
	Site     Fault = "site"     // the site answered only half, or not in time
	Link     Fault = "link"     // the computer could not be linked
	SignIn   Fault = "sign_in"  // signing in to a plan did not end well
	Start    Fault = "start"    // an agent did not start
	Terminal Fault = "terminal" // no terminal opened
	NotSent  Fault = "not_sent" // a task did not go
	NotBack  Fault = "not_back" // a result did not go back
	Run      Fault = "run"      // a teammate's task ended with an error
	Crash    Fault = "crash"    // herdctrl itself broke
)

var faults = []Fault{Files, Usage, Git, Silent, GitHub, Site, Link, SignIn, Start, Terminal, NotSent, NotBack, Run, Crash}

func (f Fault) Known() bool { return slices.Contains(faults, f) }
