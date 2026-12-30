package main

import (
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Antigravity writes each session to a transcript, whose place its docs give to hooks: https://antigravity.google/docs/hooks.
// What its lines hold was read from the real program, version 1.6.4.

func gravityPath(home, id string) string {
	return filepath.Join(home, "brain", id, ".system_generated", "logs", "transcript.jsonl")
}

func gravityID(path string) string {
	return filepath.Base(filepath.Dir(filepath.Dir(filepath.Dir(path))))
}

// gravityChats are the folders of the sessions that herdctrl can place, by ID: the last one of each folder.
func gravityChats(home string) map[string]string {
	last, out := map[string]string{}, map[string]string{}
	data, _ := os.ReadFile(filepath.Join(home, "cache", "last_conversations.json"))
	_ = json.Unmarshal(data, &last)
	for dir, id := range last {
		if id != "" && id == filepath.Base(id) {
			out[id] = dir
		}
	}
	return out
}

func gravitySessions(home, _ string, add func(string, fs.FileInfo, error)) {
	for id := range gravityChats(home) {
		path := gravityPath(home, id)
		info, err := os.Stat(path)
		add(path, info, err)
	}
}

// gravityHead knows the folder from elsewhere, because the session itself does not say it.
func gravityHead(path string, _ io.Reader) (sessionHead, error) {
	id := gravityID(path)
	return sessionHead{cwd: gravityChats(planFolder("gravity"))[id], id: id}, nil
}

// gravityAsked is what the person typed. Antigravity adds more around it.
var gravityAsked = regexp.MustCompile(`(?s)<USER_REQUEST>\n?(.*?)\n?</USER_REQUEST>`)

func parseGravitySession(r io.Reader) (Session, error) {
	s := Session{Agent: "gravity"}
	err := eachLine(r, func(e struct {
		Source, Type, Content string
		At                    time.Time `json:"created_at"`
		Code                  int       `json:"error_code"`
		Calls                 []struct {
			Name string
			Args map[string]any
		} `json:"tool_calls"`
	}) bool {
		if e.At.After(s.Last) {
			s.Last = e.At
		}
		switch {
		case e.Type == "USER_INPUT" && e.Source == "USER_EXPLICIT":
			s.Stop = nil
			if m := gravityAsked.FindStringSubmatch(e.Content); m != nil {
				s.request(m[1])
			}
		case e.Type == "PLANNER_RESPONSE":
			if s.Stop = nil; strings.TrimSpace(e.Content) != "" {
				s.Messages = append(s.Messages, e.Content)
			}
			for _, call := range e.Calls {
				for name, arg := range call.Args { // Each is JSON in a text.
					var value any
					if text, ok := arg.(string); ok && json.Unmarshal([]byte(text), &value) == nil {
						call.Args[name] = value
					}
				}
				s.Actions = append(s.Actions, call.Name+"\n"+flat(call.Args))
			}
		case e.Type == "ERROR_MESSAGE":
			if s.Stop = nil; e.Code == 429 {
				s.Stop = &Stop{At: e.At}
			}
		}
		return true
	})
	return s, err
}
