package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// tasks prints what is open. The running herdctrl looks, because a second watcher could pass a task on as well.
func (a *app) tasks() error {
	v, err := a.askWatcher()
	if err != nil {
		return err
	}
	line := func(id, title, project, state, next string) {
		if id == "" {
			id = "not passed on"
		}
		fmt.Printf("%-16s  %s\n%18s%s, in %s\n", id, clean(title), "", clean(state), project)
		if next != "" {
			fmt.Printf("%18sNext: %s\n", "", next)
		}
	}
	for _, t := range v.Tasks {
		state, next := t.now()
		line(t.ID, t.Title, t.Project, state, next)
		if t.Progress != "" {
			fmt.Printf("%18s%s\n", "", t.Progress)
		}
	}
	for _, q := range v.Requests {
		switch q.State {
		case "new":
			line(q.ID, q.Title, q.Project, fmt.Sprintf("%s asks for your help. It can use up to %.3g%% of your %s week", q.Person, q.Left, title(q.Agent)), "herdctrl take "+q.ID)
			if q.Note != "" {
				fmt.Printf("%18sIt did not start by itself: %s\n", "", clean(q.Note))
			}
		case "running":
			line(q.ID, q.Title, q.Project, title(q.Agent)+" works on it by itself for "+q.Person, "")
		case "asking":
			line(q.ID, q.Title, q.Project, "Its agent waits for an answer from "+q.Person+": "+q.Note, "")
		case "taken":
			line(q.ID, q.Title, q.Project, "You are doing it for "+q.Person, "herdctrl take "+q.ID+" opens it again")
		case "sent":
			line(q.ID, q.Title, q.Project, "You sent the result to "+q.Person, "")
		}
	}
	if len(v.Tasks)+len(v.Requests) == 0 {
		fmt.Println("Nothing is open.")
	}
	for _, p := range v.Projects {
		if p.Problem != "" {
			fmt.Printf("%s could not be checked: %s\n", p.Name, clean(p.Problem))
		}
	}
	return nil
}

// now says where a task of mine is, and what I can do about it.
func (t MyTask) now() (state, next string) {
	switch t.State {
	case "stopped":
		return title(t.Agent) + " ran out", "herdctrl pass <name> --session " + t.Session
	case "next":
		return title(t.Next) + " takes over", ""
	case "going":
		return title(t.Next) + " went on with it", ""
	case "asked":
		return t.Person + " has not answered yet", "herdctrl withdraw " + t.ID + " takes it back"
	case "taken":
		return t.Person + " is on it since " + when(t.At), t.takeBack()
	case "asking":
		return "The agent of " + t.Person + " asks: " + t.Note, "herdctrl reply " + t.ID + " --accepted " + t.Seen + " <your answer>"
	case "declined":
		return t.Person + " can't take it", cmp.Or(t.takeBack(), "herdctrl withdraw "+t.ID+", then pass it to someone else")
	case "back":
		if t.Saved {
			return "What " + t.Person + " had done is here, not finished", "herdctrl back " + t.ID
		}
		return t.Person + " finished it", "herdctrl back " + t.ID
	case "kept":
		return "The result is on the branch " + resultBranch(t.ID), "herdctrl continue " + t.ID
	}
	return "The result is in your files", "herdctrl continue " + t.ID
}

func (t MyTask) takeBack() string {
	if !t.Saved {
		return ""
	}
	return "herdctrl back " + t.ID + " shows what is saved, and can take the task back with it. herdctrl withdraw " + t.ID + " takes it back without"
}

func (a *app) askWatcher() (v View, err error) {
	off := sorry("herdctrl is not running. Open it, or run: herdctrl app")
	address, err := os.ReadFile(filepath.Join(a.home, addressFile))
	if err != nil {
		return v, off
	}
	url, key, _ := strings.Cut(string(address), "/#")
	q, err := http.NewRequest("POST", url+"/do", bytes.NewReader([]byte(`{"Do":"look"}`)))
	if err != nil {
		return v, err
	}
	q.Header.Set("X-Herdctrl-Key", key)
	res, err := (&http.Client{Timeout: 2 * time.Minute}).Do(q)
	if err != nil {
		return v, off
	}
	defer res.Body.Close()
	if err := json.NewDecoder(res.Body).Decode(&v); err != nil {
		return v, off
	}
	if res.StatusCode != http.StatusOK {
		return v, sorry(v.Problem)
	}
	return v, nil
}
