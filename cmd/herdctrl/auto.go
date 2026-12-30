package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"herdctrl/internal/check"
)

const (
	longestAlone = 3 * time.Hour // of one run with nobody here
	tries        = 3             // then a task that keeps failing goes back
)

// startsItself says whether a task may run here without me: its sender may start tasks, it is new or began that way, and
// nothing in it is odd.
func (a *app) startsItself(p *parcel) bool {
	if p.person.Rule.Offer != "start" || a.again(p.person) || p.back != nil || p.declined() || p.asks() || a.elsewhere(p) || p.odd() != "" {
		return false
	}
	return p.claim == nil || a.beganAlone(p) || a.unheard(p)
}

// unheard says whether this computer claimed a task and never heard so, because the answer got lost or it stopped right then.
// Git cannot say it, because it does not tell my computers apart.
func (a *app) unheard(p *parcel) bool {
	return p.by.cloud() && p.claim != nil && !p.declined() && !a.others(p) && p.back == nil && !exists(filepath.Join(a.home, takenFile(p)))
}

func (a *app) beganAlone(p *parcel) bool {
	var taken Taken
	return a.read(takenFile(p), &taken) == nil && taken.Alone
}

// refused says whether a task that began by itself is from someone I have since said never to. One that is open in a
// window goes on.
func (a *app) refused(p *parcel) bool {
	if p.person.Rule.Offer != "never" || p.claim == nil || p.back != nil || !a.beganAlone(p) {
		return false
	}
	free, err := a.only(p.ID)
	if err == nil {
		free()
	}
	return err == nil
}

// parentGone closes when standard input ends, which it does when the watcher ends or stops this task.
func parentGone() <-chan struct{} {
	gone := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, os.Stdin)
		close(gone)
	}()
	return gone
}

// handsIn says whether the agent already wrote what is to be sent.
func handsIn(work string) bool {
	for _, name := range []string{"return.md", "question.md"} {
		if note, err := readNote(work, name); err == nil && note != "" {
			return true
		}
	}
	return false
}

// askSender sends the question of the agent, and what is done until here.
func (a *app) askSender(p *parcel, text string, done Result) error {
	q := Question{Header{Kind: "question", ID: p.ID, From: p.To, To: p.From, Sent: time.Now().UTC()}, text}
	sealed, err := a.seal(q, p.From)
	if err == nil {
		files := map[string][]byte{"question": sealed}
		if saved, sealed := a.unfinished(p, done); saved != nil {
			files["saved"] = sealed
		}
		err = a.put(p, "ask", files)
	}
	if err == nil {
		fmt.Printf("Asked %s:\n\n%s\n", p.person.Name, text)
	}
	return err
}

// noteReply puts the sender's reply into the copy, once. The agent could have made .herdctrl a link to somewhere else,
// so nothing here leaves the copy.
func noteReply(work string, p *parcel) error {
	if p.reply == nil {
		return nil
	}
	root, err := os.OpenRoot(work)
	if err != nil {
		return err
	}
	defer root.Close()
	name := ".herdctrl/answer-" + digest(p.rawReply)[:8] + ".md"
	if _, err := root.Lstat(name); err == nil {
		return nil
	}
	if err := root.Remove(".herdctrl/question.md"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := root.MkdirAll(".herdctrl", 0o700); err != nil {
		return err
	}
	return root.WriteFile(name, []byte(marked("You asked:\n\n"+p.question.Text+"\n\nYour teammate answered:\n\n"+p.reply.Text+"\n")), 0o600)
}

// reply answers the question of a teammate's agent. With seen, only the question that I looked at.
func (a *app) reply(id, text, seen string) (string, error) {
	h, err := a.handoff(id)
	if err != nil {
		return "", err
	}
	_, p, err := a.find(h.Project, id, true)
	if err != nil {
		return "", err
	}
	if !p.asks() {
		return "", sorry("this task waits for no answer")
	}
	of := digest(p.rawQuestion)
	if seen != "" && seen != of {
		return "", sorry("there is a newer question. Look at it first")
	}
	text = shorten(hideMine(redact(strings.TrimSpace(clean(text))), a.mine()), messageLimit)
	if text == "" {
		return "", sorry("write your answer: herdctrl reply <id> <text>")
	}
	sealed, err := a.seal(Reply{Header{Kind: "reply", ID: id, From: p.From, To: p.To, Sent: time.Now().UTC()}, of, text}, p.To)
	if err == nil {
		_, err = p.by.change(p, "reply", map[string][]byte{"reply": sealed})
	}
	if err != nil {
		return "", err
	}
	if h, err = a.handoff(id); err == nil { // My own session must not ask me the same.
		h.Answers += "> " + strings.ReplaceAll(shorten(marked(p.question.Text), 4<<10), "\n", "\n> ") + "\n\nThe person here answered: " + text + "\n\n"
		err = a.saveHandoff(h)
	}
	return "Sent to " + p.person.Name, err
}

// autopilot runs teammates' tasks that start by themselves, one at a time. Each is a herdctrl take of its own, which ends
// with this process because its standard input does. The server uses it only while it holds working.
type autopilot struct {
	id      string // the task that runs, or empty
	project string
	cmd     *exec.Cmd
	quit    io.Closer
	stopped bool
	ended   chan struct{}
	failed  map[string]failure
	gaveUp  []Alert
}

type failure struct {
	times int
	last  time.Time
}

func (p *autopilot) stop() {
	if p.id == "" {
		return
	}
	p.stopped = true
	p.quit.Close()
	select {
	case <-p.ended:
	case <-time.After(time.Minute): // more than one reading of the usage takes
		end(p.cmd, true)
	}
}

// drive starts the oldest task that may start by itself, and stops one that its sender took back or that may no longer.
func (s *server) drive(v *View) {
	p := &s.watcher.auto
	if p.id != "" {
		at := slices.IndexFunc(v.Requests, func(q Request) bool { return q.ID == p.id })
		gone := at < 0 && !slices.ContainsFunc(v.Projects, func(project Project) bool {
			return project.Path == p.project && project.Problem != "" // Then its tasks are only unknown.
		})
		if at >= 0 { // I may have changed my mind about this person.
			gone = !v.Requests[at].may
		}
		if gone {
			p.stop()
		}
		return
	}
	for i := len(v.Requests) - 1; i >= 0; i-- { // They are sorted, newest first.
		q := &v.Requests[i]
		failed := p.failed[q.ID]
		if !q.auto || time.Since(failed.last) < time.Duration(failed.times)*meterEvery() {
			continue
		}
		if failed.times == tries {
			if err := s.giveUp(*q); err != nil {
				v.Problem = explain(s.home, err)
			}
			continue
		}
		began, err := s.begin(*q)
		if err != nil {
			v.Problem = explain(s.home, err)
		}
		if began {
			q.State = "running"
			return
		}
	}
}

// giveUp gives a task back that failed each time.
func (s *server) giveUp(q Request) error {
	a, err := load(true)
	if err != nil {
		return err
	}
	_, p, err := a.find(q.Project, q.ID, false)
	if err == nil && s.watcher.leaves(a, p, a.lookOnLine(), time.Now()) {
		return nil
	}
	if err == nil && p.back == nil {
		err = a.answer(p, true, "")
	}
	if err == nil {
		delete(s.watcher.auto.failed, q.ID)
		s.watcher.auto.gaveUp = append(s.watcher.auto.gaveUp, Alert{"failed-" + q.ID, "A task from " + q.Person + " did not run here, so it went back", q.Title + s.lastSaid()})
	}
	return err
}

// lastSaid is how the last run explained its end.
func (s *server) lastSaid() string {
	log, _ := os.ReadFile(filepath.Join(s.home, runningDir, "auto.log"))
	lines := strings.Split(strings.TrimSpace(string(log)), "\n")
	if why, ok := strings.CutPrefix(lines[len(lines)-1], "herdctrl: "); ok {
		return ". " + clean(why)
	}
	return ""
}

// forget ends what began by itself in this checkout and is no longer here. Someone could put its old box back.
func (a *app) forget(top string, theirs []parcel) error {
	all, err := readAll[Taken](a, takenDir)
	if err != nil {
		return err
	}
	for _, t := range all {
		if t.Alone && t.Project == top && !slices.ContainsFunc(theirs, func(p parcel) bool { return digest(p.rawTask) == t.Box }) {
			if err := a.write(record(takenDir, t.Box), Taken{At: t.At}); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *server) begin(q Request) (began bool, err error) {
	a, err := load(true)
	if err != nil {
		return false, err
	}
	free, err := a.only(q.ID)
	if err != nil { // It is open in a window.
		return false, nil
	}
	free()
	self, err := os.Executable()
	if err != nil {
		return false, err
	}
	log, err := os.OpenFile(filepath.Join(s.home, runningDir, "auto.log"), os.O_CREATE|os.O_TRUNC|os.O_RDWR, 0o600)
	if err != nil {
		return false, err
	}
	cmd := exec.Command(self, "take", q.ID, "--auto")
	cmd.Dir, cmd.Stdout, cmd.Stderr = q.Project, log, log
	ownGroup(cmd)
	quit, err := cmd.StdinPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		log.Close()
		return false, err
	}
	ended := make(chan struct{})
	p := &s.watcher.auto
	p.id, p.project, p.cmd, p.quit, p.ended, p.stopped = q.ID, q.Project, cmd, quit, ended, false
	go func() {
		err := cmd.Wait()
		log.Close()
		close(ended)
		s.working.Lock()
		defer s.working.Unlock()
		p.id = ""
		if err == nil {
			delete(p.failed, q.ID)
		} else if !p.stopped {
			if p.failed == nil {
				p.failed = map[string]failure{}
			}
			p.failed[q.ID] = failure{p.failed[q.ID].times + 1, time.Now()}
			s.notes(as(check.Run, err))
		}
		_, _ = s.lookNow(false)
	}()
	return true, nil
}

// stayAwake keeps this computer from sleeping when nobody uses it, while a task runs or while I want it to be there for
// my team. The screen can lock and turn off.
func (s *server) stayAwake(on bool) (err error) {
	if on && s.release == nil {
		s.release, err = holdAwake()
	} else if !on && s.release != nil {
		s.release()
		s.release = nil
	}
	return err
}
