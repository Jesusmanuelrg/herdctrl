package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Muse is Meta's coding agent. Meta's terms let nobody use it for someone else, so it is locked to my own tasks:
// https://dev.meta.ai/legal/terms-of-service, 10.1 (i).

// museFolders are where Muse keeps its sessions and its settings.
func museFolders() [2]string {
	return [2]string{filepath.Join(folder("XDG_DATA_HOME", ".local/share"), "muse"), filepath.Join(folder("XDG_CONFIG_HOME", ".config"), "muse")}
}

// museOff begins every start of Muse. By its own setting Meta can keep and train on what it reads, and this switches that
// off for one run, which leaves the person's setting as it is. A Muse too old to know the flag does not start.
var museOff = []string{"--contributor-mode", "off"}

var errMuseOut = sorry("you're not signed in. Run muse login in a terminal")

func museOut(_ []byte, err error) bool { return errors.Is(err, errMuseOut) }

// museUsage reads muse usage, which asks no model.
func museUsage(ctx context.Context, g agent, dir string) (Usage, error) {
	cmd := g.command(ctx, "usage", "--json")
	cmd.Dir = dir
	cmd.Env = append(cmd.Env, "MUSE_NO_AUTO_UPDATE=1") // Reading a number must not start an update.
	out, err := cmd.Output()
	if no := new(exec.ExitError); errors.As(err, &no) && strings.Contains(string(no.Stderr), "not logged in") {
		return Usage{}, errMuseOut
	}
	if err != nil {
		return Usage{}, sorry("update Muse")
	}
	return parseMuseUsage(out, time.Now())
}

type museWindow struct {
	UsedPercent *float64
	ResetsAtMs  int64
}

// at gives a window's numbers, or false when one is missing or when the window is over, because then they are old.
func (w *museWindow) at(now time.Time) (used float64, resets time.Time, ok bool) {
	if w == nil || w.UsedPercent == nil || *w.UsedPercent < 0 {
		return 0, time.Time{}, false
	}
	resets = time.UnixMilli(w.ResetsAtMs)
	return *w.UsedPercent, resets, resets.After(now)
}

func parseMuseUsage(out []byte, now time.Time) (Usage, error) {
	var e struct {
		SchemaVersion int
		Reason        string
		Allowance     *struct{ Window, Weekly *museWindow }
	}
	if json.Unmarshal(out, &e) != nil || e.SchemaVersion != 1 {
		return Usage{}, sorry("update herdctrl, because this Muse is newer than it knows")
	}
	if e.Allowance == nil {
		switch e.Reason {
		case "server_sent_no_usage": // Meta sends no numbers until the five hours begin with a first request.
			return Usage{Quiet: true}, nil
		case "api_key":
			return Usage{}, sorry("it uses a Meta API key, which has no weekly limit. herdctrl needs a Muse plan to measure usage")
		}
		return Usage{}, errNoWeek
	}
	var u Usage
	var ok bool
	if e.Allowance.Weekly == nil || e.Allowance.Weekly.UsedPercent == nil || e.Allowance.Weekly.ResetsAtMs <= 0 {
		return Usage{}, errNoWeek
	}
	if u.Percent, u.Resets, ok = e.Allowance.Weekly.at(now); !ok {
		return Usage{Quiet: true}, nil
	}
	if used, resets, ok := e.Allowance.Window.at(now); ok {
		u.Five, u.FiveResets = used, resets
	}
	return u, nil
}

// museSessions are the session files of Muse. What its subagents did is in folders below them.
func museSessions(home, _ string, add func(string, fs.FileInfo, error)) {
	files, _ := filepath.Glob(filepath.Join(home, "sessions", "*", "*", "*", "*", "session.jsonl"))
	for _, path := range files {
		info, err := os.Stat(path)
		add(path, info, err)
	}
}

func museID(path string) string { return filepath.Base(filepath.Dir(path)) }

type museRecord struct {
	Type    string `json:"payload_type"`
	At      int64  `json:"recorded_at"` // in microseconds
	Payload struct {
		Kind, Surface string
		Record        struct {
			Root string `json:"workspace_root"`
		}
		Semantic struct{ Kind string } `json:"semantic_kind"`
		Typed    []block               `json:"refill_blocks"`
		Name     string                `json:"new_name"`
		Source   json.RawMessage
		Event    struct {
			Kind, Prompt, Text, Terminal, Reason string
			Calls                                []struct{ Name, Args string } `json:"tool_calls"`
		}
	}
}

func museHead(path string, r io.Reader) (sessionHead, error) {
	head := sessionHead{id: museID(path)}
	err := eachLine(r, func(e museRecord) bool {
		if e.Type == "runtime.session.metadata" {
			head.cwd = e.Payload.Record.Root
		}
		return head.cwd == ""
	})
	return head, err
}

var museLimit = regexp.MustCompile(`Subscription quota exhausted\b.*?\bresets at (\d{4}-\d\d-\d\dT[0-9:.]+(?:Z|[+-]\d\d:\d\d))`)

// museStop reads why a turn failed. Muse names no window, but one that is more than five hours away is the week's.
func museStop(reason string, at time.Time) *Stop {
	m := museLimit.FindStringSubmatch(reason)
	if m == nil {
		return nil
	}
	resets, err := time.Parse(time.RFC3339, m[1])
	if err != nil {
		return nil
	}
	return &Stop{at, resets, resets.Sub(at) > 5*time.Hour}
}

func parseMuse(r io.Reader) (Session, error) {
	s := Session{Agent: "muse"}
	err := eachLine(r, func(e museRecord) bool {
		at := time.UnixMicro(e.At).UTC()
		if e.At > 0 && at.After(s.Last) {
			s.Last = at
		}
		p := e.Payload
		switch {
		case e.Type == "session.name.changed":
			if string(p.Source) != `"automatic"` { // Those are made up, such as pebble-pavo.
				s.Title = p.Name
			}
		case e.Type == "runtime.user_intent.accepted" && p.Surface == "main" && p.Semantic.Kind == "chat":
			s.request(textOf(p.Typed))
		case e.Type != "runtime.session" || p.Kind != "run":
		case p.Event.Kind == "started":
			s.Stop = nil
		case p.Event.Kind == "assistant_message_committed":
			if s.Stop = nil; strings.TrimSpace(p.Event.Text) != "" {
				s.Messages = append(s.Messages, p.Event.Text)
			}
		case p.Event.Kind == "assistant_tool_calls_committed":
			s.Stop = nil
			for _, call := range p.Event.Calls {
				var input any
				if json.Unmarshal([]byte(call.Args), &input) != nil {
					input = call.Args
				}
				s.Actions = append(s.Actions, call.Name+"\n"+flat(input))
			}
		case p.Event.Kind == "terminal" && p.Event.Terminal == "failed":
			s.Stop = museStop(p.Event.Reason, at)
		}
		return true
	})
	return s, err
}
