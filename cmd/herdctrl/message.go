package main

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

const (
	messageLimit = 48 << 10
	actionLimit  = 300
	filesShown   = 200
)

// titled is what a session is called: its own title, or else its first request.
func (s Session) titled() string {
	title := redact(clean(s.Title))
	if title == "" {
		title = redact(clean(s.Requests[0]))
	}
	return headline(title, 80)
}

// redacted keeps what a message can hold. It runs before any text is shortened, so half a key cannot slip past the
// patterns. It searches every word, which takes a second for a long session, so no look may call it.
func (s Session) redacted() Session {
	all := func(list []string) []string {
		out := make([]string, len(list))
		for i, text := range list {
			out[i] = redact(clean(text))
		}
		return out
	}
	s.Title, s.Summary = s.titled(), redact(clean(s.Summary))
	s.Messages, s.Actions = last(s.Messages, 5), last(s.Actions, 10)
	s.Requests, s.Waiting, s.Messages, s.Actions = all(s.Requests), all(s.Waiting), all(s.Messages), all(s.Actions)
	return s
}

// render writes the message for the next agent. The session and the note must already be redacted.
func render(s Session, note string, files []string, withheld []Withheld) string {
	for i, text := range s.Actions {
		s.Actions[i] = shorten(strings.Join(strings.Fields(text), " "), actionLimit)
	}
	first, rest := s.Requests[0], s.Requests[1:]
	for dropped := 0; dropped <= len(rest); dropped++ {
		if text := layout(s, first, rest[dropped:], dropped, note, files, withheld, messageLimit); len(text) <= messageLimit {
			return text
		}
	}
	for each := messageLimit / 2; each > 500; each /= 2 {
		if text := layout(s, first, nil, len(rest), note, files, withheld, each); len(text) <= messageLimit {
			return text
		}
	}
	return shorten(layout(s, first, nil, len(rest), note, files, withheld, 500), messageLimit)
}

func layout(s Session, first string, rest []string, dropped int, note string, files []string, withheld []Withheld, each int) string {
	var b strings.Builder
	part := func(heading string, texts ...string) {
		for _, text := range texts {
			if text != "" {
				fmt.Fprintf(&b, "### %s\n\n%s\n\n", heading, shorten(text, each))
			}
		}
	}
	fmt.Fprintf(&b, "# %s\n\n## Goal\n\n", s.Title)
	part("First request", first)
	if dropped > 0 {
		fmt.Fprintf(&b, "(%d later requests left out to save space)\n\n", dropped)
	}
	part("Later request", rest...)
	part("Request still waiting, the agent never saw it", s.Waiting...)
	b.WriteString("## Context\n\n")
	part("Note from the sender", note)
	part("Summary of the earlier work", s.Summary)
	b.WriteString("## Where it stopped\n\n")
	part("Agent message", s.Messages...)
	if len(s.Actions) > 0 {
		b.WriteString("### Last actions\n\n- " + strings.Join(s.Actions, "\n- ") + "\n\n")
	}
	b.WriteString("## Files changed\n\n" + bullets(files) + "\n## Files left out\n\n" + leftOut(withheld))
	return b.String()
}

func leftOut(withheld []Withheld) string {
	var list []string
	for _, w := range withheld {
		list = append(list, w.Path+": "+w.Reason)
	}
	return bullets(list)
}

func bullets(list []string) string {
	if len(list) == 0 {
		return "None.\n"
	}
	more := ""
	if len(list) > filesShown {
		more = fmt.Sprintf("- and %d more\n", len(list)-filesShown)
		list = list[:filesShown]
	}
	return "- " + strings.Join(list, "\n- ") + "\n" + more
}

func last(list []string, n int) []string { return list[max(0, len(list)-n):] }

func shorten(text string, limit int) string {
	const gap = " [...] "
	if len(text) <= limit {
		return text
	}
	head := (limit - len(gap)) * 2 / 3
	tail := len(text) - (limit - len(gap) - head)
	for !utf8.RuneStart(text[head]) {
		head--
	}
	for tail < len(text) && !utf8.RuneStart(text[tail]) {
		tail++
	}
	return text[:head] + gap + text[tail:]
}

// headline is the text on one line, cut after a whole word.
func headline(text string, limit int) string {
	text = strings.Join(strings.Fields(text), " ")
	if len(text) <= limit {
		return text
	}
	for !utf8.RuneStart(text[limit]) {
		limit--
	}
	text = text[:limit]
	if space := strings.LastIndexByte(text, ' '); space > limit/2 {
		text = text[:space]
	}
	return strings.TrimRight(text, " .,;:") + "…"
}
