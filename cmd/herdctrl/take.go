package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"herdctrl/internal/check"
)

type taking struct {
	id, with string // the plan that I chose, or empty
	accepted string // the digest of the task that I saw in the app and said yes to
	include  paths
	auto     bool // without anyone at this computer, until quit closes
	quit     <-chan struct{}
}

func (a *app) take(t taking) error {
	if t.auto {
		a.yes, t.quit = true, parentGone()
	}
	r, err := a.checkout(".")
	if err != nil {
		return err
	}
	all, silent := a.gather(r, false)
	if silent != nil && len(all) == 0 {
		return silent
	}
	p, err := choose(all, t.id, "take", func(p parcel) bool { return p.back == nil && !p.declined() })
	if p == nil {
		return errors.Join(err, silent)
	}
	done, err := a.only(p.ID)
	if err != nil {
		return err
	}
	defer done()
	loans, err := a.loans()
	if err != nil {
		return err
	}
	if err := a.stopped(p.person); err != nil {
		return err
	}
	if p.tooOld(time.Now()) {
		return sorryf("this task is from %s, and herdctrl starts none that is so old. Ask %s to send it again", when(p.Sent), p.person.Name)
	}
	if a.replayed(p) {
		return sorryf("you already worked on this task, and %s took it back. Someone put the old one on the remote again", p.person.Name)
	}
	work, err := a.workOf(p.Task)
	if err != nil {
		return err
	}
	if p.takenBack() {
		return sorryf("%s took this task back with what was done, so it is over here. Your copy stays in %s", p.person.Name, work)
	}
	if t.auto && !a.startsItself(p) {
		return sorryf("the task from %s does not start by itself", p.person.Name)
	}
	agent, start, unmeasured, left, err := a.lender(p.person, t, r.project().key(), loans)
	if t.auto && err != nil && p.claim != nil && exists(work) { // The usage ran out while the task waited for a reply.
		return a.handIn(t, p, work, "Its taker can lend it no more usage now.", true)
	} else if err != nil {
		return err
	} else if t.auto && unmeasured != nil {
		return sorryf("nothing starts by itself. %w", unmeasured)
	}
	if t.auto {
		if err := agent.tried(); err != nil {
			return err
		}
	}
	question := "Start " + agent.name + " on this task, with your own login?"
	if a.elsewhere(p) {
		fmt.Println("Another computer of yours, such as your cloud machine, works on this task. When you go on here, it stops there.")
	}
	if exists(work) {
		fmt.Printf("Task %s from %s: %s\nYour copy is in %s\n", p.ID, p.person.Name, clean(p.Title), work)
		question = "Continue with " + agent.name + " in this copy?"
		if p.back != nil {
			question = "You already sent a result. " + question
		}
	} else {
		fmt.Printf("From %s, %s\n\n%s\n", p.person.Name, when(p.Sent), marked(p.Message))
	}
	if unmeasured != nil {
		fmt.Printf("\n%s.\nherdctrl will not be able to stop this task at your limit.\n", capital(explain(a.home, unmeasured)))
	} else {
		fmt.Printf("\nThis task may use up to %g%% of your %s week. You have used %g%% so far.\n", left, agent.title(), start.Percent)
	}
	if p.back == nil {
		fmt.Printf("While it runs, what is done so far goes to %s, sealed. Files that look like secrets stay here.\n", p.person.Name)
	}
	if odd := p.odd(); odd != "" {
		fmt.Printf("\nLook closely before you say yes. %s\n", odd)
	}
	if !(t.accepted == digest(p.rawTask) && unmeasured == nil) && !a.ask(question, p.Patch) {
		fmt.Println("Nothing was started.")
		return nil
	}
	fresh := !exists(work)
	if fresh {
		if err := r.needBase(p.Base); err != nil {
			return err
		}
		if err := r.unpack(p.Task, work); err != nil {
			return err
		}
	}
	select {
	case <-t.quit:
		return errQuit
	default:
	}
	moved := a.elsewhere(p)
	// The line takes a result only from the link that claimed the task, and my machine has a new link each time that it starts.
	if p.claim == nil || p.declined() || (a.others(p) || p.elsewhere) && p.back == nil || a.unheard(p) {
		if err := a.answer(p, false, ""); err != nil {
			if !moved && (errors.Is(err, errHeld) || errors.Is(a.lookAgain(p, ""), errHeld)) { // Both asked at once.
				if fresh {
					_ = os.RemoveAll(work)
				}
				if !t.auto {
					fmt.Println("Another computer of yours took this task just now, so nothing was started here.")
				}
				return nil
			}
			return errors.Join(sorryf("this task is no longer open. %s may have taken it back", p.person.Name), err)
		}
		if err := a.write(takenFile(p), Taken{p.claim.Sent, t.auto, r.top, digest(p.rawTask), digest(p.rawClaim)}); err != nil {
			return err
		}
	}
	if err := noteReply(work, p); err != nil {
		return err
	}
	if t.auto && handsIn(work) { // It was done, and only sending it failed.
		return a.handIn(t, p, work, "", false)
	}
	var loan Loan
	blind, against, began := 0, check.Rest(""), time.Now() // blind counts the readings that failed in a row
	meter := func() bool { return false }
	if unmeasured == nil {
		loan = Loan{Task: p.ID, Person: p.person.Key, Agent: agent.name, Account: a.account(agent.name), Began: time.Now().UTC(), Resets: start.Resets}
		file := record(loansDir, p.ID+"-"+random()[:8])
		last := start
		meter = func() bool {
			// One failed reading changes nothing. The next one counts everything since the last good one.
			now, err := agent.usage(a.home)
			if err == nil {
				loan.Used, loan.Resets, last, blind = used(loan.Used, last, now), now.Resets, now, 0
			} else if o := (objection{}); errors.As(err, &o) {
				against = o.Rest
			} else {
				blind++
			}
			var kept Loan // The person may have moved to a new key since.
			if err := a.read(file, &kept); err == nil && kept.Person != "" {
				loan.Person = kept.Person
			}
			if err := a.write(file, loan); err != nil {
				fmt.Fprintln(os.Stderr, "herdctrl:", explain(a.home, err))
			}
			return against != "" || loan.Used >= left || blind >= 3 || t.auto && time.Since(loan.Began) > longestAlone
		}
	}
	model, err := a.settings.claudeModel(p.Model)
	if err != nil && agentOf(agent.name) == "claude" {
		return err
	}
	var over error
	saved := time.Now()
	save := func() bool {
		if time.Since(saved) >= saveEvery() {
			over = a.save(p, work)
			saved = time.Now()
		}
		return over != nil
	}
	if err := a.hold(agent.name, true); err != nil && !moved { // My machine stops at its next save when it had this very task.
		return err
	}
	defer func() { _ = a.hold(agent.name, false) }()
	held := time.Now()
	says := check.Hears(agentOf(agent.name))
	watch := func() bool {
		if time.Since(held) > time.Minute {
			held = time.Now()
			_ = a.hold(agent.name, true)
		}
		if !t.auto { // The agent has the terminal, so only its session says what happened.
			if why, ok := objected(work, agent.name, began); ok {
				against = why
			}
		}
		return meter() || against != ""
	}
	stopped, err := agent.start(job{home: a.home, work: work, model: model, others: a.settings.Projects, meter: watch, save: save, says: says, alone: t.auto, quit: t.quit})
	why := ""
	if against = cmp.Or(says.Rest, against); against != "" {
		err := a.rest(agent.name, against, time.Now())
		if err == nil { // The cloud has to know before it hears that the account is free.
			err = a.shareRests(a.site)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "herdctrl:", explain(a.home, err))
		}
	}
	switch {
	case errors.Is(err, errQuit):
		return err
	case over != nil:
		fmt.Printf("\nStopped, because %s. Nothing more was sent. Your copy stays in %s\n", explain(a.home, over), work)
		return nil
	case against != "": // No other plan of mine goes on with it, or that one could be next.
		said, do := against.Says(agent.name)
		fmt.Printf("\nStopped. %s %s\nherdctrl starts nothing on it until you choose Go on in the app. What is done can go back now.\n", said, do)
		why, stopped = check.NoResult.String(), true
		if against == check.Policy {
			why = check.Provider.String()
		}
	case says.Ended:
		return sorryf("%s is no longer signed in here. Your copy stays in %s", agent.title(), work)
	case stopped && blind >= 3:
		why = "herdctrl stopped it, because it could no longer read its taker's usage."
		fmt.Printf("\nStopped, because herdctrl could no longer read how much of your %s week is used. What is done can go back now.\n", agent.title())
	case stopped && loan.Used < left:
		why = fmt.Sprintf("herdctrl stopped it after %g hours.", longestAlone.Hours())
		fmt.Printf("\nStopped, because this task ran for %g hours. What is done can go back now.\n", longestAlone.Hours())
	case stopped:
		why = "herdctrl stopped it to keep to the usage that its taker allows."
		fmt.Printf("\nStopped, because this task reached the %g%% of your week that you allow. What is done can go back now.\n", left)
	case err != nil:
		explain(a.home, fmt.Errorf("%s ended with an error: %w", agent.name, err))
		said := agent.name + " ended with an error"
		if words := wordsOf(err); words != "" { // Mostly it only ended, and the terminal shows why.
			said += ". " + capital(words)
		}
		fmt.Println("\n" + ended(said))
		why = agent.title() + " ended with an error."
	default:
		why = agent.title() + " ended without a note."
	}
	return a.handIn(t, p, work, why, stopped)
}

// handIn sends back what is in the copy: the result, or with nobody here also the agent's question. When the agent left
// no note, why says how it ended.
func (a *app) handIn(t taking, p *parcel, work, why string, stopped bool) error {
	again := fmt.Sprintf("Your work is kept in %s. To continue: herdctrl take %s", work, p.ID)
	result, files, err := collect(p.Task, work, t.include, a.mine())
	if err != nil {
		return errors.Join(err, sorry(again))
	}
	if t.auto && result.Note == "" {
		if question, err := readNote(work, "question.md"); err != nil {
			return err
		} else if question != "" && !stopped {
			err := a.askSender(p, hideMine(nowhere(question, work), a.mine()), result)
			if errors.Is(err, errHeld) {
				return leave(work)
			}
			return err
		}
	}
	if result.Note == "" && t.auto && !stopped && len(result.Patch) == 0 {
		return sorry(why)
	}
	if result.Note == "" && (stopped || t.auto) {
		result.Note = notFinished + why
	}
	if result.Note == "" && (a.yes || len(result.Patch) == 0) {
		fmt.Println("The agent did not write its return note, so nothing was sent.\n" + again)
		return nil
	}
	if p.back != nil && same(*p.back, result) {
		fmt.Println("This result was already sent. Nothing is new.")
		return nil
	}
	fmt.Printf("\n# Going back to %s\n\n%s## Files changed\n\n%s", p.person.Name, result.text(), bullets(files))
	if !a.ask("Send this back to "+p.person.Name+"?", result.Patch) {
		fmt.Println("Nothing was sent. " + again)
		return nil
	}
	result.Sent = time.Now().UTC()
	sealed, err := a.seal(result, p.From)
	if err == nil {
		err = a.put(p, "finish", map[string][]byte{"result": sealed})
	}
	if errors.Is(err, errHeld) {
		return leave(work)
	} else if err != nil {
		return as(check.NotBack, errors.Join(sorryf("the result was not sent. %s may have taken the task back", p.person.Name), err, sorry(again)))
	}
	fmt.Printf("Sent. %s can now run: herdctrl back %s\n", p.person.Name, p.ID)
	return a.write(takenFile(p), Taken{At: result.Sent})
}

// leave ends the work here when another computer of mine went on. Nothing failed, so there is nothing to try again.
func leave(work string) error {
	fmt.Printf("\nNothing was sent, because %v. Your copy stays in %s\n", errHeld, work)
	return nil
}

// Taken says when I took a task, and whether it started by itself and is not over.
type Taken struct {
	At           time.Time
	Alone        bool
	Project, Box string // the checkout and the digest of the box, for one that started by itself
	Claim        string // the digest of the claim that I made here
}

// takenFile records that I took this very box. Each box is sealed anew, so the same task that its sender passes again
// is another one.
func takenFile(p *parcel) string { return record(takenDir, digest(p.rawTask)) }

// replayed says whether this is a box that I took before, on any of my computers, and that someone put back without my claim.
func (a *app) replayed(p *parcel) bool {
	if p.claim != nil {
		return false
	}
	knows, err := a.knows()
	_, taken := knows.Note.Taken[digest(p.rawTask)]
	return taken || err != nil || exists(filepath.Join(a.home, takenFile(p)))
}

// tooOld says whether nobody may start a task any more. My computers remember only for so long which ones they took.
func (p parcel) tooOld(now time.Time) bool { return p.claim == nil && now.Sub(p.Sent) > takenFor }

// workOf is where the copy for a task is. Another task under the same ID gets another copy.
func (a *app) workOf(t Task) (string, error) {
	t.Sent = time.Time{}
	data, err := json.Marshal(t)
	return filepath.Join(a.home, workDir, t.ID+"-"+digest(data)[:8]), err
}

// lender is the plan of mine that runs this person's task: the one chosen with --with, or else the first in my order that may
// work in this project, with lend room and usage left.
func (a *app) lender(p Person, t taking, project string, loans []Loan) (g agent, start Usage, unmeasured error, left float64, err error) {
	names := a.turns(project, true)
	for _, name := range a.lenders() {
		if a.plans[name].Kind == "" && !slices.Contains(names, name) { // The app may never have looked whose it is.
			names = append(names, name)
		}
	}
	if len(names) == 0 { // Then they say why.
		names = a.lenders()
	}
	if _, ok := agents[agentOf(t.with)]; ok && !lends(t.with) {
		return g, start, nil, 0, neverLends(t.with)
	} else if a.site.Machine && ok && !signsIn(t.with) {
		return g, start, nil, 0, sorryf("%s does not run on a cloud machine", title(t.with))
	} else if t.with != "" {
		names = []string{t.with}
	}
	var whys []string
	for _, name := range names {
		if g, err = findAgent(name); err != nil {
			if t.with != "" {
				return g, start, nil, 0, err
			}
			continue
		}
		if err := g.mayAlone(); t.auto && err != nil {
			whys = append(whys, inWords(err))
			continue
		}
		start, unmeasured = g.usage(a.home)
		if a.plans[name].Kind == "" {
			found, org := g.whose(start)
			if err := a.learn(map[string]Plan{name: found}, map[string]string{name: org}); err != nil {
				return g, start, nil, 0, err
			}
		}
		left, why, barred := a.room(p, name, project, start, loans, time.Now())
		if barred {
			why = "your " + title(name) + " can't work here: " + why
		}
		if why == "" {
			return g, start, unmeasured, left, nil
		}
		if !slices.Contains(whys, why) {
			whys = append(whys, why)
		}
	}
	if len(whys) == 0 {
		return g, start, nil, 0, sorry("no agent in your order can run a teammate's task here. " + noneLends())
	}
	return g, start, nil, 0, sorryf("not started, because %s", strings.Join(whys, ", and "))
}

// noneLends says which agents never run a teammate's task.
func noneLends() string {
	out := ""
	for _, name := range agentNames {
		if !lends(name) {
			out += title(name) + " never does, "
		}
	}
	if out == "" {
		return "None of them is installed"
	}
	return out + "and the others are not installed"
}

// answer tells the sender that I take the task, or that I do not. Why is only for a task that nobody's agent should do.
func (a *app) answer(p *parcel, declined bool, why check.Why) error {
	claim := Claim{Header{Kind: "claim", ID: p.ID, From: p.To, To: p.From, Sent: time.Now().UTC()}, declined, why, a.publicName()}
	sealed, err := a.seal(claim, p.From)
	if err != nil {
		return err
	}
	tip, err := p.by.change(p, "claim", map[string][]byte{"claim": sealed})
	if err != nil {
		return err
	}
	p.tip, p.claim, p.rawClaim = tip, &claim, sealed
	if exists(filepath.Join(a.home, takenFile(p))) {
		return a.write(takenFile(p), Taken{At: claim.Sent})
	}
	return nil
}

// choose finds the task with this ID, or the only open one. It returns nil after it has told the person why
// there is nothing to do.
func choose(all []parcel, id, command string, open func(parcel) bool) (*parcel, error) {
	if id != "" {
		i := slices.IndexFunc(all, func(p parcel) bool { return p.ID == id })
		if i < 0 {
			return nil, sorry("this task is not here. Whoever sent it may have taken it back")
		}
		return &all[i], nil
	}
	waiting := slices.DeleteFunc(slices.Clone(all), func(p parcel) bool { return !open(p) })
	switch len(waiting) {
	case 0:
		fmt.Printf("Nothing to %s.\n", command)
		return nil, nil
	case 1:
		return &waiting[0], nil
	}
	for _, p := range waiting {
		fmt.Printf("%s  %s  %s  %s\n", p.ID, p.person.Name, when(p.Sent), clean(p.Title))
	}
	fmt.Printf("\nChoose one: herdctrl %s <id>\n", command)
	return nil, nil
}

// unpack builds the separate copy. It appears under its final name only when it is complete.
func (r repo) unpack(task Task, work string) error {
	building := work + ".new"
	if err := errors.Join(os.RemoveAll(building), os.MkdirAll(building, 0o700)); err != nil {
		return err
	}
	c := at(building)
	for _, args := range [][]string{
		{"init", "--quiet", "--template=", "--initial-branch=herdctrl"},
		{"fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--update-shallow", r.top, task.Base},
		{"update-ref", "refs/heads/herdctrl", task.Base},
		{"config", "core.hooksPath", "/dev/null"},
	} {
		if _, err := c.run(nil, args...); err != nil {
			return err
		}
	}
	s, done, err := c.scratch(true)
	if err != nil {
		return err
	}
	defer done()
	sent, err := s.apply(task.Base, task.Patch)
	if err != nil {
		return err
	}
	// A link can also come from a commit that is already on the remote.
	files, err := s.all(sent)
	if err == nil {
		err = s.noLinksOut(files)
	}
	if err != nil {
		return err
	}
	if _, err := c.run(nil, "read-tree", "-u", "--reset", sent); err != nil {
		return err
	}
	// The project may hold a .herdctrl of its own, even one that is a link to somewhere else.
	notes := filepath.Join(building, ".herdctrl")
	if err := errors.Join(os.RemoveAll(notes), writeFile(filepath.Join(notes, "task.md"), []byte(marked(task.Message))),
		writeFile(filepath.Join(building, ".git", "info", "exclude"), []byte(".herdctrl\n"))); err != nil {
		return err
	}
	return os.Rename(building, work)
}

func collect(task Task, work string, include, mine []string) (Result, []string, error) {
	result := Result{Header: Header{Kind: "result", ID: task.ID, From: task.To, To: task.From}}
	var err error
	if result.Summary, err = readNote(work, "summary.md"); err != nil {
		return result, nil, err
	}
	if result.Note, err = readNote(work, "return.md"); err != nil {
		return result, nil, err
	}
	result.Summary, result.Note = hideMine(nowhere(result.Summary, work), mine), hideMine(nowhere(result.Note, work), mine)
	s, done, err := alone(work)
	if err != nil {
		return result, nil, err
	}
	defer done()
	sent, err := s.apply(task.Base, task.Patch)
	if err != nil {
		return result, nil, err
	}
	left, err := s.stage(sent)
	if err != nil {
		return result, nil, err
	}
	if left, err = s.again(sent, left); err != nil {
		return result, nil, err
	}
	var files []string
	result.Patch, files, result.Withheld, err = s.pack(sent, include, mine)
	result.Withheld = append(result.Withheld, left...)
	return result, files, err
}

func readNote(work, name string) (string, error) {
	root, err := os.OpenRoot(work)
	if err != nil {
		return "", err
	}
	defer root.Close()
	f, err := root.OpenFile(filepath.Join(".herdctrl", name), os.O_RDONLY|withoutWaiting, 0)
	if at, bad := root.Lstat(filepath.Join(".herdctrl", name)); err != nil && bad == nil && at.Mode()&os.ModeSymlink != 0 {
		return "", nil // The agent made it a link to somewhere else. Then there is no note, and what is done still goes back.
	}
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() { // The agent could have made it a pipe, which never ends.
		return "", err
	}
	data, err := io.ReadAll(io.LimitReader(f, 1<<20))
	return shorten(redact(strings.TrimSpace(clean(string(data)))), messageLimit), err
}

func same(x, y Result) bool {
	x.Sent, y.Sent = time.Time{}, time.Time{}
	return alike(x, y)
}

func (r Result) text() string {
	out := ""
	if r.Summary != "" {
		out += "## Summary\n\n" + r.Summary + "\n\n"
	}
	note := r.Note
	if note == "" {
		note = "The agent wrote no return note."
	}
	out += noteHeading + note + "\n\n"
	if len(r.Withheld) > 0 {
		out += "## Files left out\n\n" + leftOut(r.Withheld) + "\n"
	}
	return marked(out)
}
