package check

import (
	"bytes"
	"encoding/json"
	"regexp"
	"sync"
)

// Heard listens to an agent while it works. It believes only what the program itself reports in lines of its own: that a
// request failed, how the run ended and what it used. What the model said and what a command printed are inside of other
// lines and count for nothing, or a hostile task could end the help of an account by printing that it is on hold.
type Heard struct {
	agent string
	Over  chan struct{} // closed as soon as going on could harm the account

	mu     sync.Mutex
	line   []byte
	skip   bool // the rest of a line that is too long
	Tokens int64
	Limit  bool // the plan is used up
	Ended  bool // the provider no longer takes the login
	Rest   Rest
	no     int // refused requests, one after the other
	slow   int
}

func Hears(agent string) *Heard { return &Heard{agent: agent, Over: make(chan struct{})} }

const lineMax = 32 << 20

func (h *Heard) Write(p []byte) (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for more := p; len(more) > 0; {
		line, after, whole := bytes.Cut(more, []byte("\n"))
		if h.skip = h.skip || len(h.line)+len(line) > lineMax; !h.skip {
			h.line = append(h.line, line...)
		}
		if whole {
			if !h.skip {
				h.read(h.line)
			}
			h.line, h.skip = h.line[:0], false
		}
		more = after
	}
	return len(p), nil
}

// Done reads the last line, which can lack its end.
func (h *Heard) Done() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.read(h.line)
	h.line = nil
}

// read needs h.mu.
func (h *Heard) read(line []byte) {
	var e struct {
		Type, Subtype string
		Event         string // only from Antigravity, and the next two
		Step          struct {
			Type  string `json:"step_type"`
			State string
		} `json:"step_update"`
		Failed  bool            `json:"is_error"`
		Result  json.RawMessage // a text from Claude Code, and more from Antigravity
		Message json.RawMessage // a text only in Codex's own errors
		Error   json.RawMessage // a name from Claude Code, and more from Codex
		Status  int             `json:"error_status"`
		Ended   int             `json:"api_error_status"`
		Usage   struct {
			In      int64 `json:"input_tokens"` // Codex counts its cached ones in here
			Out     int64 `json:"output_tokens"`
			Cached  int64 `json:"cache_read_input_tokens"` // Claude does not
			ToCache int64 `json:"cache_creation_input_tokens"`
		}
	}
	if json.Unmarshal(line, &e) != nil {
		return
	}
	var text string
	switch {
	case h.agent == "claude" && e.Type == "system" && e.Subtype == "api_retry": // It would try up to ten times.
		_ = json.Unmarshal(e.Error, &text)
		h.objects(text, e.Status, "", false)
	case h.agent == "claude" && e.Type == "assistant" && e.Error == nil: // A request went through.
		h.no, h.slow = 0, 0
	case h.agent == "claude" && e.Type == "result":
		h.Tokens += e.Usage.In + e.Usage.Out + e.Usage.Cached + e.Usage.ToCache
		if e.Failed { // Else it is what the model said.
			_ = json.Unmarshal(e.Result, &text)
			h.objects("", e.Ended, text, true)
		}
	case h.agent == "codex" && e.Type == "error":
		_ = json.Unmarshal(e.Message, &text)
		h.objects("", 0, text, false)
	case h.agent == "codex" && e.Type == "turn.failed":
		var why struct{ Message string }
		_ = json.Unmarshal(e.Error, &why)
		h.objects("", 0, why.Message, true)
	case h.agent == "codex" && e.Type == "item.completed":
		h.no, h.slow = 0, 0
	case h.agent == "codex" && e.Type == "turn.completed":
		h.Tokens += e.Usage.In + e.Usage.Out
	case h.agent == "gravity" && e.Event == "step_update" && e.Step.Type == "agent_response" && e.Step.State == "DONE":
		h.no, h.slow = 0, 0
	case h.agent == "gravity" && e.Event == "result":
		var end struct {
			Status, Error string
			Usage         struct {
				In  int64 `json:"input_tokens"`
				Out int64 `json:"output_tokens"` // with its thoughts
			}
		}
		_ = json.Unmarshal(e.Result, &end)
		h.Tokens += end.Usage.In + end.Usage.Out
		if end.Status == "ERROR" {
			h.objects("", 0, end.Error, true)
		}
	}
}

// objects takes one failed request: the name that Claude Code gives it, its status and its text. last is a failure that the
// agent itself does not try again.
func (h *Heard) objects(name string, status int, text string, last bool) {
	rest, limit, ended := Objection(name, status, text)
	h.Limit, h.Ended = h.Limit || limit, h.Ended || ended
	switch rest {
	case SaidNo: // One can be a login that is just renewed.
		if h.no++; h.no < 2 && !last {
			rest = ""
		}
	case Slow: // A provider that is busy for a moment also says this.
		if h.slow++; h.slow < 3 && !last {
			rest = ""
		}
	}
	if h.Rest == "" {
		h.Rest = rest
	}
	if h.Rest != "" || h.Ended {
		select {
		case <-h.Over:
		default:
			close(h.Over)
		}
	}
}

// What the agents and their providers say. docs/SAFETY.md has where each comes from, and which ones nobody confirmed.
var (
	named = map[string]Rest{"account_on_hold": OnHold, "oauth_org_not_allowed": Organization, "verification_required": Verify}

	limitText = regexp.MustCompile(`(?i)hit your (\w+ )?(limit|spend cap)|usage limit (reached|exceeded)|could use more tokens than you have left|out of credits|credit balance is too low|quota (exceeded|reached|exhausted)|exhausted your (quota|capacity)`)

	objections = []struct {
		says *regexp.Regexp
		rest Rest
	}{
		{regexp.MustCompile(`(?i)account (is|was|has been) (on hold|disabled|suspended|deactivated|banned|restricted|locked)|account_(deactivated|suspended|on_hold)|(unusual|suspicious) activity|claude\.ai/restricted`), OnHold},
		{regexp.MustCompile(`(?i)(organization|workspace) (is|was|has been) (disabled|suspended|deactivated)|organization has disabled|invalid_workspace_selected|codex_workspace_access_denied`), Organization},
		{regexp.MustCompile(`(?i)verif(y|ication of) (your|that you)|(account|identity|age|phone|organization) verification|verification[_ ](is )?required|must be verified`), Verify},
		{regexp.MustCompile(`(?i)\[ACTION REQUIRED\]|(accept|updated?|changes? to|review) (the |our |its |new )*(consumer |commercial )?terms`), Terms},
		{regexp.MustCompile(`(?i)usage polic(y|ies)|/legal/aup|flagged (for|a) |can[’']t help with this|policy violation|violat\w+ (of )?(our|the) `), Policy},
	}
	slowText = regexp.MustCompile(`(?i)\b429\b|too many requests|limiting requests|rate limit`)
	noText   = regexp.MustCompile(`(?i)\b40[13]\b|unauthorized|forbidden|authentication_error|permission_error`)
	// Something on the way there said this, and not the provider.
	onTheWay = regexp.MustCompile(`(?i)before it reached`)
)

// Objection says what a failed request means for the account: something that its owner has to see to, a plan that is used up,
// or a login that is over. Most failures are none of them.
func Objection(name string, status int, text string) (rest Rest, limit, over bool) {
	if r := named[name]; r != "" {
		return r, false, false
	}
	for _, o := range objections {
		if o.says.MatchString(text) {
			return o.rest, false, false
		}
	}
	switch {
	case limitText.MatchString(text), name == "billing_error":
		return "", true, false
	case Ended(text):
		return "", false, true
	case onTheWay.MatchString(text):
	case status == 429, name == "rate_limit", slowText.MatchString(text):
		return Slow, false, false
	case status == 401, status == 403, name == "authentication_failed", noText.MatchString(text):
		return SaidNo, false, false
	}
	return "", false, false
}

// loginEnded is what agents say about a login that is still in its file, but that the provider no longer takes: it is too old,
// was taken back, or another computer renewed it. Only signing in again helps then.
var loginEnded = regexp.MustCompile(`(?i)login expired|not logged in|authentication failed or timed out|run .?muse login|run /login|log ?in again|sign in again|oauth (access )?token (revoked|has expired|has been revoked)|refresh[_ ]token[_ ](was |has )?(already |been )*(expired|reused|used|invalidated|revoked)`)

// Ended says whether an agent says so.
func Ended(text string) bool { return loginEnded.MatchString(text) }
