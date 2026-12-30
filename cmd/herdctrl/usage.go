package main

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"herdctrl/internal/check"
)

// Usage is how much of this week an agent's own account has used, as the agent itself reports it. Five is the
// same for the five-hour window, when the agent reports one.
type Usage struct {
	Agent      string
	Percent    float64
	Resets     time.Time
	Five       float64
	FiveResets time.Time
	Quiet      bool   // the agent says how much is left only once it is used, so there is no number now
	tier       string // what the agent calls the plan, when it says so here
	account    string // see app.account
	there      bool   // on another computer of mine
}

func (u Usage) left(now time.Time) bool {
	return u.Percent < 100 && (u.Five < 100 || now.After(u.FiveResets))
}

// after keeps a full week that the agent told of before it fell silent, until that week is over.
func (u Usage) after(had Usage, now time.Time) Usage {
	if u.Quiet && !had.Quiet && had.Percent >= 100 && now.Before(had.Resets) {
		return had
	}
	return u
}

var errNoWeek = sorry("it has no weekly limit that herdctrl could read. Sign in to it with a subscription")

// usage asks the agent's own command. Neither question reaches a model, so it costs nothing.
func (g agent) usage(dir string) (Usage, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second) // Claude Code alone can take 25
	defer cancel()
	u, err := about(g.name).usage(ctx, g, dir)
	u.Agent = g.name
	if err != nil {
		return u, sorryf("herdctrl can't see how much of your %s week is used. %w", g.title(), err)
	}
	return u, nil
}

func claudeUsage(ctx context.Context, g agent, dir string) (Usage, error) {
	cmd := g.command(ctx, "--safe-mode", "-p", "/usage", "--no-session-persistence", "--output-format", "stream-json", "--verbose")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return Usage{}, cmp.Or(objects(string(out)), sorry("open Claude Code, sign in and update it"))
	}
	for line := range bytes.Lines(out) {
		var e struct {
			Report struct {
				Limits struct {
					List []struct {
						Group    string
						Percent  float64
						ResetsAt time.Time `json:"resets_at"`
						Scope    *struct{}
					} `json:"limits"`
				} `json:"rate_limits"`
			} `json:"usage_report"`
		}
		if json.Unmarshal(line, &e) != nil {
			continue
		}
		// A limit with a scope covers only one model.
		for _, l := range e.Report.Limits.List {
			if l.Group == "weekly" && l.Scope == nil && !l.ResetsAt.IsZero() {
				return Usage{Percent: l.Percent, Resets: l.ResetsAt}, nil
			}
		}
	}
	return Usage{}, errNoWeek
}

// objects reads what an agent says when it gets no numbers.
func objects(said string) error {
	if why, _, _ := check.Objection("", 0, said); ofAccount(why) {
		return objection{why}
	}
	return nil
}

func codexUsage(ctx context.Context, g agent, dir string) (Usage, error) {
	cmd := g.command(ctx, "app-server")
	cmd.Dir = dir
	in, err1 := cmd.StdinPipe()
	out, err2 := cmd.StdoutPipe()
	if err := errors.Join(err1, err2); err != nil {
		return Usage{}, err
	}
	if err := cmd.Start(); err != nil {
		return Usage{}, err
	}
	defer func() { in.Close(); _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	_, err := fmt.Fprint(in, `{"id":0,"method":"initialize","params":{"clientInfo":{"name":"herdctrl","title":"herdctrl","version":"1"}}}
{"method":"initialized"}
{"id":1,"method":"account/rateLimits/read"}
`)
	if err != nil {
		return Usage{}, err
	}
	type window struct {
		UsedPercent        float64
		WindowDurationMins int
		ResetsAt           int64
	}
	lines := bufio.NewReader(out)
	for {
		line, err := lines.ReadBytes('\n')
		if err != nil {
			return Usage{}, sorry("open Codex, sign in and update it")
		}
		var e struct {
			ID     *int
			Error  *struct{ Message string }
			Result struct {
				RateLimits struct {
					PlanType           string
					Primary, Secondary *window
				}
			}
		}
		if json.Unmarshal(line, &e) != nil || e.ID == nil || *e.ID != 1 {
			continue
		}
		if e.Error != nil {
			return Usage{}, cmp.Or(objects(e.Error.Message), sorryFor(errors.New(e.Error.Message), "open Codex, sign in and update it"))
		}
		u, weekly := Usage{tier: e.Result.RateLimits.PlanType}, false
		for _, w := range []*window{e.Result.RateLimits.Primary, e.Result.RateLimits.Secondary} {
			switch {
			case w == nil || w.ResetsAt == 0:
			case w.WindowDurationMins >= week:
				u.Percent, u.Resets, weekly = w.UsedPercent, time.Unix(w.ResetsAt, 0), true
			case w.WindowDurationMins == 300:
				u.Five, u.FiveResets = w.UsedPercent, time.Unix(w.ResetsAt, 0)
			}
		}
		if !weekly {
			return Usage{tier: u.tier}, errNoWeek
		}
		return u, nil
	}
}

// gravityUsage reads agy usage, which only reads the quota. herdctrl starts agy without a model, so its default
// model counts, and that is a Gemini model.
func gravityUsage(ctx context.Context, g agent, dir string) (Usage, error) {
	cmd := g.command(ctx, "usage", "--json")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return Usage{}, sorry("open agy, sign in with a Google account and update it")
	}
	return parseGravity(out)
}

type gravityGroup struct {
	Name    string
	Buckets []struct {
		Window            string
		RemainingFraction float64   `json:"remaining_fraction"`
		ResetTime         time.Time `json:"reset_time"`
	}
}

func parseGravity(out []byte) (Usage, error) {
	var e struct {
		Command struct {
			Data struct{ Groups []gravityGroup }
		}
	}
	if json.Unmarshal(out, &e) != nil || len(e.Command.Data.Groups) == 0 {
		return Usage{}, sorry("update agy")
	}
	groups := e.Command.Data.Groups
	group := groups[max(0, slices.IndexFunc(groups, func(g gravityGroup) bool { return strings.HasPrefix(strings.ToLower(g.Name), "gemini") }))]
	var u Usage
	weekly := false
	for _, b := range group.Buckets {
		used := math.Round((1-b.RemainingFraction)*1000) / 10
		switch b.Window {
		case "weekly":
			u.Percent, u.Resets, weekly = used, b.ResetTime, true
		case "5h":
			u.Five, u.FiveResets = used, b.ResetTime
		}
	}
	if !weekly {
		return Usage{}, errNoWeek
	}
	return u, nil
}

// used adds up what was used since the first reading, also when the week turned over in between.
func used(before float64, from, to Usage) float64 {
	if to.Resets.Sub(from.Resets).Abs() > time.Hour {
		return before + to.Percent
	}
	return before + max(0, to.Percent-from.Percent)
}

func (g agent) title() string { return title(g.name) }

// title is what a plan is called where there is no room for what I bought, such as Claude or Claude 2.
func title(name string) string {
	number := strings.TrimPrefix(name, agentOf(name))
	return strings.TrimSpace(about(name).title + " " + number)
}

func installed() []agent {
	var out []agent
	for _, name := range planNames() {
		if g, err := findAgent(name); err == nil {
			out = append(out, g)
		}
	}
	return slices.Clip(out)
}

func (a *app) printUsage() error {
	for _, g := range installed() {
		u, err := g.usage(a.home)
		if err != nil {
			fmt.Printf("%-11s %s\n", g.title(), explain(a.home, err))
			continue
		}
		if u.Quiet {
			fmt.Printf("%-11s says how much is left once you use it\n", g.title())
			continue
		}
		fmt.Printf("%-11s %g%% of this week used", g.title(), u.Percent)
		if !u.Resets.IsZero() {
			fmt.Printf(", resets %s (in %s)", when(u.Resets), time.Until(u.Resets).Round(time.Hour))
		}
		if !u.FiveResets.IsZero() {
			fmt.Printf(". %g%% of these five hours, resets %s", u.Five, when(u.FiveResets))
		}
		fmt.Println()
	}
	return nil
}
