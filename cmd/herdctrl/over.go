package main

import (
	"bytes"
	"errors"
	"slices"
	"time"
)

// When I start anew, whoever has my old computer still has the key that my people know. The line tells those who are on it.
// The others hear it in the project itself: the box over-<name of the old key> has a notice for each of them, sealed with
// the old key and our secret, so nobody else can say it for me. It only stops a key. The thief could write one too, so it
// brings in no new key. They could also delete mine, and then each look of mine puts it back until we connected again.

// Over is a key that I had, with the notices that were sealed before it went.
type Over struct {
	Key   string
	At    time.Time
	Boxes map[string][]byte // by the key of the person
}

// notice is what one person reads. Next is the key that I have now.
type notice struct {
	Header
	Next string
}

func overBox(key string) string { return "over-" + digest([]byte(key))[:16] }

func overFor(key string) string { return digest([]byte(key))[:16] }

// lastWords seals the notices for everyone who could still take my key for me.
func (a *app) lastWords(next string, now time.Time) (Over, error) {
	o := Over{Key: a.key, At: now.UTC(), Boxes: map[string][]byte{}}
	for _, p := range a.people {
		if a.again(p) {
			continue
		}
		box, err := a.seal(notice{Header{Kind: "over", ID: overFor(a.key), From: a.key, To: p.Key, Sent: now}, next}, p.Key)
		if err != nil {
			return o, err
		}
		o.Boxes[p.Key] = box
	}
	return o, nil
}

// keepOver can run twice with the same one.
func (a *app) keepOver(o Over) error {
	var all []Over
	if err := a.read(overFile, &all); err != nil || o.Key == "" {
		return err
	}
	return a.write(overFile, append(slices.DeleteFunc(all, func(had Over) bool { return had.Key == o.Key }), o))
}

// tellOver keeps my notices on this remote, for the people here with whom I have yet to connect again.
func (a *app) tellOver(r repo, boxes map[string]string) error {
	var all []Over
	if err := a.read(overFile, &all); err != nil {
		return err
	}
	problems := []error{a.endInvitations(r, boxes, all)}
	project := r.project().key()
	for _, o := range all {
		name, files := overBox(o.Key), map[string][]byte{}
		for _, p := range a.people {
			if box := o.Boxes[p.Key]; box != nil && o.Key != a.key && len(a.peers[p.Key].Secrets) == 0 && a.worksWith(p, project) {
				files[overFor(p.Key)] = box
			}
		}
		tip := boxes[name]
		if len(files) == 0 {
			if tip != "" {
				problems = append(problems, r.drop(name, tip))
			}
			continue
		}
		there := 0
		if tip != "" {
			var specs []string
			for file := range files {
				specs = append(specs, tip+":"+file)
			}
			err := r.fetchBoxes(map[string]string{name: tip})
			if err == nil {
				err = r.blobs(specs, smallBox, func(spec string, data []byte) {
					if bytes.Equal(files[spec[len(tip)+1:]], data) {
						there++
					}
				})
			}
			if err != nil {
				problems = append(problems, err)
				continue
			}
		}
		if there < len(files) {
			if _, err := r.push(name, tip, files); err != nil { // Another checkout of the same project may have been faster.
				if now, silent := r.boxes(remoteLimit); silent != nil || now[name] == tip {
					problems = append(problems, err)
				}
			}
		}
	}
	return errors.Join(problems...)
}

// endInvitations takes back the invitations that name a key I had, or whoever accepts one would be connected to the thief.
// Only the computer that made one has its file, so the box itself says whose it is. After a week they are over by themselves.
func (a *app) endInvitations(r repo, boxes map[string]string, all []Over) error {
	var old []string
	for _, o := range all {
		if o.Key != a.key && time.Since(o.At) < inviteFor {
			old = append(old, o.Key)
		}
	}
	offers := map[string]string{}
	for name, tip := range boxes {
		if askName.MatchString(name) {
			offers[name] = tip
		}
	}
	if len(old) == 0 || len(offers) == 0 {
		return nil
	}
	if err := r.fetchBoxes(offers); err != nil {
		return err
	}
	var specs []string
	for _, tip := range offers {
		specs = append(specs, tip+":key")
	}
	mine := map[string]bool{}
	problems := []error{r.blobs(specs, smallBox, func(spec string, public []byte) { mine[spec] = slices.Contains(old, keyOf(public)) })}
	for name, tip := range offers {
		if mine[tip+":key"] {
			problems = append(problems, r.drop(name, tip))
		}
	}
	return errors.Join(problems...)
}

// hearOver holds the people whose old key says here that it is over, until we connect again. If that was wrong, I remove
// them and connect with them once more.
func (a *app) hearOver(r repo, boxes map[string]string) error {
	next := map[string]string{} // by the old key
	for _, p := range a.people {
		name := overBox(p.Key)
		tip := boxes[name]
		if tip == "" || p.Held != "" {
			continue
		}
		if err := r.fetchBoxes(map[string]string{name: tip}); err != nil {
			return err
		}
		if err := r.blobs([]string{tip + ":" + overFor(a.key)}, smallBox, func(_ string, raw []byte) {
			var n notice
			if a.open(raw, p.Key, &n, Header{Kind: "over", ID: overFor(p.Key), From: p.Key, To: a.key}) && isKey(n.Next) && n.Next != p.Key &&
				!slices.ContainsFunc(a.removed, func(g Gone) bool { return g.Key == p.Key && g.At.After(n.Sent) }) {
				next[p.Key] = n.Next
			}
		}); err != nil {
			return err
		}
	}
	if len(next) == 0 {
		return nil
	}
	hold := func(people []Person) {
		for i, p := range people {
			if p.Held == "" {
				people[i].Held = next[p.Key]
			}
		}
	}
	hold(a.people)
	now, err := load(true) // Someone may have changed since, and a look goes on with what it read.
	if err != nil {
		return err
	}
	done, err := now.change()
	if err != nil {
		return err
	}
	defer done()
	hold(now.people)
	return now.savePeople()
}
