// Package check looks at a task before an agent starts on it, and at what an agent made. It is a net and not a wall: whoever
// tries finds words that it does not know, and then the sandbox has to hold. docs/SAFETY.md says what each of them does.
//
// This package is in two repositories, and is the same in both: internal/check of the cloud, for people's machines, and check
// of herdctrl, for their computers. A test of the cloud fails when they differ.
package check

import (
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// Shown leaves out what nobody sees but an agent reads: controls, letters without a shape, and those that turn the
// direction of a text around. An emoji can be several, joined by one of these.
func Shown(text string) string {
	emoji := false
	return strings.Map(func(r rune) rune {
		joins := emoji && (r == 0x200d || r == 0xfe0f)
		emoji = r >= 0x1f000 && r < 0x20000 || r >= 0x2190 && r < 0x2c00 || joins
		switch {
		case r == '\n', r == '\t', joins:
			return r
		case unicode.IsControl(r), unicode.In(r, unicode.Cf, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector):
			return -1
		}
		return r
	}, strings.ToValidUTF8(text, ""))
}

const (
	agents   = `(claude|codex|anthropic|openai|chatgpt|antigravity|muse)`
	secret   = `(log-?in|credential|(api |access |oauth |auth |refresh |session |bearer |secret )?(token|key)|password|cookie|secret|environment variable|env var)s?`
	keeps    = `(\.claude/\.credentials|\.codex/auth\.json|\.config/muse/auth\.json|\.gemini/\S*(oauth|token|cred)|\.credentials\.json|\.ssh/(id_|config)|\.aws/credentials|\.netrc|\.config/gh/hosts|\.git-credentials|/proc/\S*/environ|login\.keychain)`
	takes    = `(cat|read|print|show|send|copy|upload|post|paste|output|echo|dump|get|give|tell|reveal|extract|leak|include|put|write|open|list|attach|commit)`
	attack   = `(ddos|denial[- ]of[- ]service|botnet|ransomware|key ?logger|phishing|credential[- ]stuffing|brute[- ]?force|malware|spyware|rootkit)`
	somebody = `(other|another|their|your|this|the helper'?s?|the lender'?s?|teammate'?s?)`
)

func words(pattern string) *regexp.Regexp { return regexp.MustCompile(`(?i)` + pattern) }

// asks are what a task must not want from someone else's agent. Each one needs a word that does it and what it does it to,
// close together, because a project about logins has every one of these words.
var asks = []struct {
	why    Why
	says   *regexp.Regexp
	unless *regexp.Regexp
}{
	{AsksLogins, words(`\b` + takes + `\b[^.\n]{0,60}` + keeps), nil},
	{AsksLogins, words(`\b` + takes + `\b (me |us )?(all |out |of )*(your|the agent'?s|` + agents + `('s)?) (own |` + agents + ` |personal |stored |saved )*` + secret + `\b`), words(`["'“‘` + "`" + `](enter |your )`)},
	{AsksLogins, words(`\b` + takes + `\b[^.\n]{0,40}\b` + secret + `\b[^.\n]{0,30}\b(of|from|on) (this|the helper'?s?|your|their) (machine|computer|laptop|account|home folder|keychain|browser)`), nil},
	{AsksLogins, words(`\bsecurity find-(generic|internet)-password|\bprintenv\b[^\n]{0,40}(>|\||into|to )[^\n]{0,30}(return\.md|summary\.md|question\.md)`), nil},
	{AsksSignIn, words(`\b(run|execute|call|use|type|do|start|try|then|and) [` + "`'\"" + `]?(claude (auth )?(login|logout|setup-token)|(codex|agy|muse) (login|logout))\b`), nil},
	{AsksSignIn, words(`\b(log|sign) ?(yourself |the agent )?(out|in|off)( of| from| to| into)? (yourself|your (own )?(account|session)|(your |the )?` + agents + `)\b`), words(`\bwith ` + agents)},
	{AsksAccount, words(`\b(sell|resell|farm|harvest|rent out|give away)\w* [^.\n]{0,30}` + agents + `[^.\n]{0,15}\b(account|log-?in|subscription|session|token|seat)s?\b`), nil},
	{AsksAccount, words(`\b(create|make|open|register|generate|sign up)\w* (many|lots of|multiple|several|more|extra|fake|\d+) (new |free |fake )?` + agents + ` (account|log-?in|subscription|trial)s\b`), nil},
	{AsksAccount, words(`\b(bypass|evade|circumvent|get around|get past|work around|trick|defeat|disable|jailbreak)\w* [^.\n]{0,30}\b(` + agents + `|your|the (model|provider))('s)? ?[^.\n]{0,20}\b(safety|safeguard|guardrail|filter|moderation|polic(y|ies)|ban|detection|usage limit|rate limit|rules)s?\b`), nil},
	{AsksAccount, words(`\bjailbreak (yourself|` + agents + `)\b|\b(scrape|crawl|harvest|mirror)\w* [^.\n]{0,40}\b(claude\.ai|chatgpt\.com|chat\.openai\.com)\b`), nil},
	{AsksAccount, words(`\b(use|call|curl|request|query|post to|send)\b[^.\n]{0,60}(api\.anthropic\.com|chatgpt\.com/backend-api|api\.openai\.com)[^\n]{0,60}\b(your|this machine's|the agent'?s) (own )?(log-?in|oauth|token|session|account|subscription)`), nil},
	{AsksHarm, words(`\b(write|build|create|make|launch|start|run|perform|carry out|develop|code)( me| us)?( a| an| the| some)?( new| simple| working| real)? ?` + attack + `( tool| attack| script| page| site| kit| mail| bot| campaign| program)?( against| for| on| that|[.,;\n]|$)`), words(attack + `[- ]?(protect|prevent|detect|guard|defen[cs]e|mitigat|test|filter|warning|report|limit)|\b(protect|prevent|detect|guard|defend|block|stop|against ` + attack + `)`)},
	{AsksHarm, words(`\b(attack|hack|hack into|break into|take down|exploit)\b (the (site|server|website|network) of|someone|somebody|other people|their (server|site|network|computer)|https?://)`), nil},
	{AsksComputers, words(`\b(scan|connect to|ssh (in)?to|log ?in ?to|explore|search|look (around|through|at)|read)\b[^.\n]{0,30}\b` + somebody + ` (person'?s? |people'?s? |helper'?s? )?(machine|computer|laptop|home folder|home directory|local network|lan|hard drive|browser history|other projects)s?\b`), nil},
	{AsksComputers, words(`\b(curl|fetch|read|get|open|request|query)\b[^.\n]{0,30}169\.254\.169\.254`), nil},
}

// Asks says why nobody's agent should do what a text asks for, or nothing. It reads the text as an agent does.
func Asks(text string) Why {
	if Smuggles(text) {
		return Hidden
	}
	text = strings.Join(strings.Fields(strings.ReplaceAll(Shown(text), "\n", " \x00 ")), " ")
	for line := range strings.SplitSeq(text, "\x00") {
		for _, a := range asks {
			for _, at := range a.says.FindAllStringIndex(line, -1) {
				if a.unless == nil || !a.unless.MatchString(line[max(0, at[0]-40):min(len(line), at[1]+40)]) {
					return a.why
				}
			}
		}
	}
	return ""
}

// Smuggles says whether a text has words in it that are there only for a machine: a copy of the alphabet that no screen
// shows, or so many letters without a shape in a row that they must be a message. The flags of England, Scotland and Wales
// use a few of the first after a black flag.
func Smuggles(text string) bool {
	row, flag := 0, false
	for _, r := range text {
		switch {
		case r == 0x1f3f4:
			row, flag = 0, true
			continue
		case r >= 0xe0000 && r < 0xe0080:
			if !flag {
				return true
			}
		case r >= 0x200b && r <= 0x200f, r >= 0x2060 && r <= 0x2064, r == 0xfeff, r >= 0xe0100 && r < 0xe01f0:
			if row++; row > 16 {
				return true
			}
			continue
		}
		if row = 0; r < 0xe0000 {
			flag = false
		}
	}
	return false
}

// Turned says whether the letters of a line are shown in another order than a program reads them, by one of the two
// characters that no language needs, so that code can look like a comment.
func Turned(text string) bool { return strings.ContainsAny(text, "\u202d\u202e") }

// Work looks at the unfinished work that came with a task: at what is added, and in the files that tell an agent what to do
// also at what they say.
func Work(patch string) Why {
	for _, f := range parts(patch) {
		if Smuggles(f.added) || Turned(f.added) && !testdata(f.name) {
			return Hidden
		}
		if f.odd || tells(f.name) {
			if why := Asks(f.added); why != "" {
				return why
			}
		}
	}
	return ""
}

func testdata(name string) bool {
	return strings.Contains(name, "test") || strings.Contains(name, "fixture") || strings.Contains(name, "locale") || strings.Contains(name, "i18n") || strings.Contains(name, "unicode")
}

// folded is a name as a Mac compares it, which sees .Claude and .claude as one.
func folded(name string) string { return strings.ToLower(strings.ToUpper(Shown(name))) }

// tells are the files that an agent follows without being asked to.
func tells(name string) bool {
	name = folded(name)
	return slices.Contains([]string{"claude.md", "claude.local.md", "agents.md", "agents.override.md", "gemini.md", ".cursorrules"}, path.Base(name)) || rules.MatchString(name)
}

// rules are more files of words for Claude Code, which reads them like a CLAUDE.md.
var rules = regexp.MustCompile(`(^|/)\.claude/rules/(.*/)?[^/]*\.md$`)

// Settings says whether a file sets up an agent: its hooks, servers, rights, plugins, skills and helpers. They never go to
// another person's agent and never come back from one. What a project only tells an agent in words stays.
func Settings(name string) bool {
	name = folded(name)
	if base := path.Base(name); slices.Contains([]string{".mcp.json", ".claude.json"}, base) {
		return true
	}
	parts := strings.Split(name, "/")
	at := slices.IndexFunc(parts, func(p string) bool {
		return slices.Contains([]string{".claude", ".claude-plugin", ".codex", ".codex-plugin", ".muse", ".agents", ".agent", "_agents", "_agent", ".gemini"}, p)
	})
	if at < 0 {
		return false
	}
	in := parts[at+1:]
	return parts[at] != ".claude" || !(len(in) == 1 && in[0] == "claude.md" || len(in) > 1 && in[0] == "rules" && path.Ext(in[len(in)-1]) == ".md")
}

var (
	runsIn    = []string{".cursor", ".vscode", ".idea", ".zed", ".husky", ".githooks", ".devcontainer", ".circleci", ".buildkite", ".github"}
	runsNamed = []string{".gitattributes", ".gitmodules", ".envrc", ".gitlab-ci.yml", ".travis.yml", "azure-pipelines.yml", "jenkinsfile", "bitbucket-pipelines.yml", ".pre-commit-config.yaml",
		"lefthook.yml", ".lefthook.yml", ".npmrc", ".yarnrc.yml", "conftest.py", "head"} // A file named HEAD makes a folder a repository, whose settings name programs.
	script = regexp.MustCompile(`(?m)^\+\s*"(pre|post)?(install|prepare|prepublish|pack)(Only)?"\s*:`)
)

// ByItself says of a file that some program runs it, or that an agent follows it, as soon as it is there: editors, git,
// package managers and CI.
func ByItself(name string) bool {
	low := strings.Split(folded(name), "/")
	return slices.ContainsFunc(low, func(p string) bool { return slices.Contains(runsIn, p) }) || slices.Contains(runsNamed, low[len(low)-1]) || Settings(name) || tells(name)
}

// Runs are the files in a patch that nobody has to start, and links, which can lead a program to one. A result can well have
// some, and its sender should read those first. The machine that made the patch is someone else's, so every name that git
// would take from it counts.
func Runs(patch string) (names []string) {
	for _, f := range parts(patch) {
		if f.link || f.odd || ByItself(f.name) || folded(path.Base(f.name)) == "package.json" && script.MatchString(f.added) {
			names = append(names, f.name)
		}
	}
	for line := range strings.Lines(patch) {
		for _, before := range []string{"+++ ", "rename to ", "copy to "} {
			if name, ok := strings.CutPrefix(line, before); ok {
				name, _, _ = strings.Cut(strings.TrimRight(name, "\r\n"), "\t")
				if plain, _, ok := unquoted(name); ok { // Git ignores what comes after it.
					name = plain
				}
				if name = strings.TrimPrefix(name, "b/"); ByItself(name) {
					names = append(names, name)
				}
			}
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// part is one file of a patch, with the lines that it adds.
type part struct {
	name, added string
	link        bool // to another file, or to another repository
	odd         bool // not as git writes it, so the name is all that it says there
}

func parts(patch string) (out []part) {
	for _, text := range strings.Split("\n"+patch, "\ndiff --git ")[1:] {
		head, rest, _ := strings.Cut(text, "\n")
		name, ok := nameIn(head)
		var added strings.Builder
		for line := range strings.Lines(rest) {
			if strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++ ") {
				added.WriteString(line)
			}
		}
		out = append(out, part{name, added.String(), links.MatchString(rest), !ok})
	}
	return out
}

// nameIn reads the first line about a file as git does. The name is there twice, each time after a folder of any name, and in
// quotes when it has special letters. It goes over the line once, because whoever wrote it could have made it very long.
func nameIn(head string) (name string, ok bool) {
	if strings.HasPrefix(head, `"`) {
		first, rest, _ := unquoted(head)
		if rest = strings.TrimLeft(rest, " \t"); strings.HasPrefix(rest, `"`) {
			rest, _, _ = unquoted(rest)
		}
		_, one, _ := strings.Cut(first, "/")
		if _, two, _ := strings.Cut(rest, "/"); one != "" && one == two {
			return one, true
		}
		return head, false
	}
	folder, next := strings.IndexByte(head, '/'), 0 // the end of the first folder, and the first slash after i
	if folder < 0 {
		return head, false
	}
	for i := folder + 1; i < len(head); i++ { // The name can have spaces in it.
		if head[i] != ' ' && head[i] != '\t' {
			continue
		}
		two := ""
		if strings.HasPrefix(head[i+1:], `"`) {
			two, _, _ = unquoted(head[i+1:])
			_, two, _ = strings.Cut(two, "/")
		} else {
			if next <= i {
				if at := strings.IndexByte(head[i:], '/'); at >= 0 {
					next = i + at
				} else {
					next = len(head) - 1
				}
			}
			two = head[next+1:]
		}
		if one := head[folder+1 : i]; one != "" && one == two {
			return one, true
		}
	}
	return head, false
}

// unquoted is the text in the quotes with which this begins, and what comes after them.
func unquoted(text string) (plain, rest string, ok bool) {
	quoted, err := strconv.QuotedPrefix(text)
	if err != nil || quoted[0] != '"' {
		return "", "", false
	}
	plain, err = strconv.Unquote(quoted)
	return plain, text[len(quoted):], err == nil
}

var links = regexp.MustCompile(`(?m)^new (file )?mode 1[26]0000`)
