package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"herdctrl/internal/check"
)

type Session struct {
	Agent, ID, Title, Summary, Model     string
	Requests, Waiting, Messages, Actions []string
	Last                                 time.Time
	Stop                                 *Stop
	Against                              check.Rest // what the provider said against the account, when it did
	AgainstAt                            time.Time
}

// Stop says that a usage limit ended the session, and that nothing has run in it since.
type Stop struct {
	At, Resets time.Time // no Resets when the session does not tell it
	Weekly     bool
}

var (
	// Claude Code and its hosts wrap text that no person typed in tags such as <task-notification>.
	injected = regexp.MustCompile(`^\s*<[a-z]+(-[a-z]+)+[\s>]`)
	reminder = regexp.MustCompile(`(?s)<system-reminder>.*?</system-reminder>`)
	codexOwn = regexp.MustCompile(`^\s*(<environment_context|<skill|<user_instructions|<turn_aborted|# AGENTS\.md)`)
)

type block struct {
	Type, Text, Name string
	Input            any
}

// blocks reads message content, which is either plain text or a list.
func blocks(raw json.RawMessage) []block {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return []block{{Type: "text", Text: text}}
	}
	var list []block
	_ = json.Unmarshal(raw, &list)
	return list
}

func textOf(list []block) string {
	var parts []string
	for _, b := range list {
		if b.Text != "" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// flat writes tool input as plain text. JSON escapes would hide a key from the secret patterns.
func flat(v any) string {
	switch v := v.(type) {
	case map[string]any:
		var parts []string
		for _, k := range slices.Sorted(maps.Keys(v)) {
			parts = append(parts, k+": "+flat(v[k]))
		}
		return strings.Join(parts, "\n")
	case []any:
		var parts []string
		for _, item := range v {
			parts = append(parts, flat(item))
		}
		return strings.Join(parts, " ")
	case string:
		return v
	}
	return fmt.Sprint(v)
}

// eachLine skips lines that are not JSON, such as a last line still being written.
func eachLine[T any](r io.Reader, use func(T) bool) error {
	lines := bufio.NewReaderSize(r, 1<<16)
	for {
		line, err := lines.ReadBytes('\n')
		var entry T
		if json.Unmarshal(line, &entry) == nil && !use(entry) {
			return nil
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// claudeLimit is what Claude Code records when a usage limit refuses an answer.
type claudeLimit struct {
	Status, RateLimitType string
	ResetsAt              int64
}

type apiError struct {
	Info *claudeLimit `json:"rate_limit_info"`
}

// hit says whether my plan is out. The limit named here covers one model only, and Claude Code goes on with another.
func (l *claudeLimit) hit() bool {
	return l != nil && l.Status == "rejected" && l.ResetsAt > 0 && l.RateLimitType != "seven_day_overage_included"
}

func parseClaude(r io.Reader) (Session, error) {
	type entry struct {
		Type, Operation, Reason, TurnOrigin, PromptSource, CustomTitle, AiTitle string
		Timestamp                                                               time.Time
		IsMeta, IsSidechain, IsCompactSummary, IsApiErrorMessage                bool
		Content                                                                 json.RawMessage
		Message                                                                 struct {
			Model   string
			Content json.RawMessage
		}
		ApiErrorParams apiError
		Error          json.RawMessage // the name of an API error. Other entries have more here
		ApiErrorStatus json.RawMessage
	}
	s := Session{Agent: "claude"}
	var custom, made string
	var queue []string
	err := eachLine(r, func(e entry) bool {
		if e.IsSidechain {
			return true
		}
		if e.Timestamp.After(s.Last) {
			s.Last = e.Timestamp
		}
		list := blocks(e.Message.Content)
		switch e.Type {
		case "custom-title":
			custom = e.CustomTitle
		case "ai-title":
			made = e.AiTitle
		case "queue-operation":
			text := textOf(blocks(e.Content))
			switch e.Operation {
			case "enqueue":
				queue = append(queue, text)
			case "dequeue", "remove":
				at := 0
				if e.Operation == "remove" && text != "" {
					at = slices.Index(queue, text)
				}
				if at >= 0 && at < len(queue) {
					queue = slices.Delete(queue, at, at+1)
				}
				// A prompt taken up while the agent was working has no entry of its own.
				if e.Reason == "absorbed_mid_turn" {
					s.request(text)
				}
			}
		case "user":
			byHost := slices.Contains([]string{"typed", "queued", "sdk"}, e.PromptSource) &&
				(e.TurnOrigin == "" || e.TurnOrigin == "sdk")
			switch {
			case e.IsCompactSummary:
				s.Summary = textOf(list)
			case e.IsMeta || slices.ContainsFunc(list, func(b block) bool { return b.Type == "tool_result" }):
			case e.TurnOrigin == "human" || byHost:
				s.request(textOf(list))
			}
		case "assistant":
			if info := e.ApiErrorParams.Info; info.hit() {
				s.Stop = &Stop{e.Timestamp, time.Unix(info.ResetsAt, 0), strings.HasPrefix(info.RateLimitType, "seven_day")}
			}
			if e.IsApiErrorMessage { // The program writes this, and not the model.
				var name string
				var status int
				_, _ = json.Unmarshal(e.Error, &name), json.Unmarshal(e.ApiErrorStatus, &status)
				if why, _, _ := check.Objection(name, status, textOf(list)); why != "" {
					s.Against, s.AgainstAt = why, e.Timestamp
				}
				return true
			}
			if len(list) > 0 {
				s.Stop, s.Against = nil, ""
			}
			for _, name := range claudeModels {
				if strings.Contains(e.Message.Model, name) {
					s.Model = name
				}
			}
			for _, b := range list {
				if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
					s.Messages = append(s.Messages, b.Text)
				} else if b.Type == "tool_use" {
					s.Actions = append(s.Actions, b.Name+"\n"+flat(b.Input))
				}
			}
		}
		return true
	})
	for _, text := range queue {
		if text != "" && !injected.MatchString(text) {
			s.Waiting = append(s.Waiting, text)
		}
	}
	if s.Title = custom; s.Title == "" {
		s.Title = made
	}
	return s, err
}

func (s *Session) request(text string) {
	text = strings.TrimSpace(reminder.ReplaceAllString(text, ""))
	if text != "" && !injected.MatchString(text) && !codexOwn.MatchString(text) {
		s.Requests = append(s.Requests, text)
	}
}

const week = 7 * 24 * 60

type codexWindow struct {
	Used     float64 `json:"used_percent"`
	Minutes  int     `json:"window_minutes"`
	ResetsAt int64   `json:"resets_at"`
}

// codexLimits is what Codex last read of its limits. Reached is empty until a limit stops it.
type codexLimits struct {
	Primary, Secondary *codexWindow
	Reached            string `json:"rate_limit_reached_type"`
}

// stop is the window that ran out, or else the fullest one, as a Stop at this time.
func (l codexLimits) stop(at time.Time) *Stop {
	var out *codexWindow
	for _, w := range []*codexWindow{l.Primary, l.Secondary} {
		if w != nil && w.ResetsAt > 0 && (out == nil || w.Used > out.Used || w.Used >= 100 && w.Minutes > out.Minutes) {
			out = w
		}
	}
	if out == nil {
		return nil
	}
	return &Stop{at, time.Unix(out.ResetsAt, 0), out.Minutes >= week}
}

func (l codexLimits) full() bool {
	return l.Primary != nil && l.Primary.Used >= 100 || l.Secondary != nil && l.Secondary.Used >= 100
}

// parseCodex reads a Codex session. A reading at 100% alone is no stop, because credits can let the work go on.
func parseCodex(r io.Reader) (Session, error) {
	type entry struct {
		Type      string
		Timestamp time.Time
		Payload   struct {
			Type, Role, Name, Arguments, Message string
			Input                                any
			Content                              json.RawMessage
			RateLimits                           *codexLimits    `json:"rate_limits"`
			ErrorInfo                            json.RawMessage `json:"codex_error_info"`
		}
	}
	s := Session{Agent: "codex"}
	var limits codexLimits
	answered := true
	err := eachLine(r, func(e entry) bool {
		if e.Timestamp.After(s.Last) {
			s.Last = e.Timestamp
		}
		p := e.Payload
		switch {
		case e.Type == "event_msg" && p.Type == "token_count" && p.RateLimits != nil:
			limits = *p.RateLimits
			if limits.Reached != "" {
				s.Stop = limits.stop(e.Timestamp)
			}
		case e.Type == "event_msg" && p.Type == "error":
			if strings.Contains(string(p.ErrorInfo), "usage_limit_exceeded") || strings.Contains(p.Message, "hit your usage limit") {
				s.Stop = limits.stop(e.Timestamp)
			}
		case e.Type == "event_msg" && p.Type == "task_started":
			answered = false
		case e.Type == "event_msg" && p.Type == "task_complete":
			if !answered && limits.full() {
				s.Stop = limits.stop(e.Timestamp)
			}
		case e.Type == "event_msg" && p.Type == "turn_aborted":
			s.Stop = nil
		case e.Type == "compacted" && p.Message != "":
			s.Summary = p.Message
		case e.Type != "response_item":
		case p.Type == "message" && p.Role == "user":
			s.request(textOf(blocks(p.Content)))
		case p.Type == "message" && p.Role == "assistant":
			answered, s.Stop = true, nil
			if text := textOf(blocks(p.Content)); text != "" {
				s.Messages = append(s.Messages, text)
			}
		case p.Type == "function_call":
			answered, s.Stop = true, nil
			var input any
			if json.Unmarshal([]byte(p.Arguments), &input) != nil {
				input = p.Arguments
			}
			s.Actions = append(s.Actions, p.Name+"\n"+flat(input))
		case p.Type == "custom_tool_call":
			answered, s.Stop = true, nil
			s.Actions = append(s.Actions, p.Name+"\n"+flat(p.Input))
		}
		return true
	})
	return s, err
}

func folder(variable, name string) string {
	if dir := os.Getenv(variable); dir != "" {
		return dir
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, name)
}

// encoded is what Claude Code makes of a path, to name its folder for that project.
func encoded(path string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '-'
	}, path)
}

// filedUnder says whether Claude Code's folder for a project path starts with this encoded path.
func filedUnder(name, encoded string) bool {
	return len(name) >= len(encoded) && sameFolder(name[:len(encoded)], encoded)
}

// filedAt says whether Claude Code filed the session under exactly this checkout. The others file by date or by ID.
func (f sessionFile) filedAt(top string) bool {
	return f.byProject() && sameFolder(filepath.Base(filepath.Dir(f.path)), encoded(top))
}

// filedApart says whether Claude Code filed the session under a path that does not even start like this checkout.
func (f sessionFile) filedApart(top string) bool {
	return f.byProject() && !filedUnder(filepath.Base(filepath.Dir(f.path)), encoded(top))
}

func (f sessionFile) byProject() bool { return agentOf(f.agent) == "claude" }

type sessionFile struct {
	agent, path string
	changed     time.Time
}

// findSession reads the newest session that a person worked on in this checkout, or the one with this ID.
func findSession(top, id string) (Session, error) {
	var files []sessionFile
	if id == "" {
		files = sessionFiles(top, time.Time{})
	} else {
		files = slices.DeleteFunc(sessionFiles("", time.Time{}), func(f sessionFile) bool { return !about(f.agent).named(f.path, id) })
	}
	slices.SortFunc(files, func(x, y sessionFile) int { return y.changed.Compare(x.changed) })
	for _, f := range files {
		s, ok, err := f.read(top, id != "")
		if err != nil {
			return s, err
		}
		if ok {
			return s, nil
		}
	}
	if id != "" {
		return Session{}, sorryf("no chat with the session %s is on this computer", id)
	}
	return Session{}, sorry("no chat of Claude, Codex, Antigravity or Muse was found for this project")
}

// sessionFiles lists the session files changed since then, of Claude only for this checkout when one is given.
func sessionFiles(top string, since time.Time) []sessionFile {
	var out []sessionFile
	for _, plan := range planNames() {
		about(plan).list(planFolder(plan), encoded(top), func(path string, info fs.FileInfo, err error) {
			if err == nil && info.Mode().IsRegular() && strings.HasSuffix(path, ".jsonl") && info.ModTime().After(since) {
				out = append(out, sessionFile{plan, path, info.ModTime()})
			}
		})
	}
	return out
}

func claudeSessions(home, encoded string, add func(string, fs.FileInfo, error)) {
	folders, _ := os.ReadDir(filepath.Join(home, "projects"))
	for _, dir := range folders {
		if !filedUnder(dir.Name(), encoded) {
			continue
		}
		files, _ := os.ReadDir(filepath.Join(home, "projects", dir.Name()))
		for _, f := range files {
			info, err := f.Info()
			add(filepath.Join(home, "projects", dir.Name(), f.Name()), info, err)
		}
	}
}

func claudeNamed(path, id string) bool { return filepath.Base(path) == id+".jsonl" }

func codexSessions(home, _ string, add func(string, fs.FileInfo, error)) {
	_ = filepath.WalkDir(filepath.Join(home, "sessions"), func(path string, f fs.DirEntry, err error) error {
		if err == nil && !f.IsDir() {
			info, err := f.Info()
			add(path, info, err)
		}
		return nil
	})
}

func codexNamed(path, id string) bool { return strings.HasSuffix(filepath.Base(path), "-"+id+".jsonl") }
func newest(files []sessionFile, n int) []sessionFile {
	files = slices.Clone(files)
	slices.SortFunc(files, func(x, y sessionFile) int { return y.changed.Compare(x.changed) })
	return files[:min(n, len(files))]
}

// limitWords are in what an agent writes when a limit stops it. A look then reads what it really says.
var limitWords = regexp.MustCompile(`"rate_limit_info":\s*\{|usage_limit_exceeded|hit your usage limit|"rate_limit_reached_type":\s*"|Subscription quota exhausted|"error_code":\s*429`)

// ranOut says whether a limit stopped a session since the last look, so that nobody waits for the next one. It reads only
// the end of files that changed.
func (s *server) ranOut() (out bool) {
	s.showing.Lock()
	defer s.showing.Unlock()
	for i, f := range s.fresh {
		info, err := os.Stat(f.path)
		if err != nil || !info.ModTime().After(f.changed) {
			continue
		}
		s.fresh[i].changed = info.ModTime()
		if file, err := os.Open(f.path); err == nil {
			end, _ := io.ReadAll(io.NewSectionReader(file, max(0, info.Size()-8<<10), 8<<10))
			file.Close()
			out = out || limitWords.Match(end)
		}
	}
	return out
}

// read parses the file if it belongs to this checkout and a person asked for something in it.
func (f sessionFile) read(top string, named bool) (Session, bool, error) {
	file, err := os.Open(f.path)
	if err != nil {
		return Session{}, false, err
	}
	defer file.Close()
	head, err := about(f.agent).head(f.path, file)
	// Claude can file a session under this checkout after it started in another folder.
	filedHere := f.filedAt(top) && !sameFolder(encoded(head.cwd), encoded(top))
	if err != nil || head.subagent || !named && !filedHere && !inCheckout(head.cwd, top) {
		return Session{}, false, err
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return Session{}, false, err
	}
	s, err := about(f.agent).parse(file)
	s.Agent, s.ID = f.agent, head.id
	return s, len(s.Requests) > 0, err
}

func inCheckout(cwd, top string) bool {
	real, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return false
	}
	if rel, err := filepath.Rel(top, real); err != nil || !filepath.IsLocal(rel) {
		return false
	}
	around, err := at(real).line("rev-parse", "--show-toplevel")
	return err == nil && filepath.FromSlash(around) == top
}

func (f sessionFile) cwd() (string, error) {
	file, err := os.Open(f.path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	head, err := about(f.agent).head(f.path, file)
	return head.cwd, err
}

type sessionHead struct {
	cwd, id  string
	subagent bool
}

func claudeHead(path string, r io.Reader) (sessionHead, error) {
	head, err := firstFolder(r)
	head.id = strings.TrimSuffix(filepath.Base(path), ".jsonl")
	return head, err
}

func codexHead(_ string, r io.Reader) (sessionHead, error) { return firstFolder(r) }

// firstFolder reads the first entry that names a folder, with the ID that Codex has there.
func firstFolder(r io.Reader) (head sessionHead, err error) {
	err = eachLine(r, func(e struct {
		Cwd     string
		Payload struct {
			Cwd, ID string
			Source  json.RawMessage
		}
	}) bool {
		head = sessionHead{e.Cwd + e.Payload.Cwd, e.Payload.ID, strings.Contains(string(e.Payload.Source), `"subagent"`)}
		return head.cwd == ""
	})
	return head, err
}
