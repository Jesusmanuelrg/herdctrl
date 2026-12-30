package main

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// knob is one setting as the commands show and change it.
type knob struct {
	name, values string
	get          func() string
	set          func(string) error
	words        []string // the only ones it can be, for a choice
}

// chosen says whether each choice among these is one of its words.
func chosen(knobs []knob) bool {
	return !slices.ContainsFunc(knobs, func(k knob) bool { return k.words != nil && !slices.Contains(k.words, k.get()) })
}

func choice(name string, at *string, values ...string) knob {
	return knob{name: name, words: values, values: strings.Join(values, " or "), get: func() string { return *at }, set: func(to string) error {
		if !slices.Contains(values, to) {
			return sorryf("%s is %s", name, strings.Join(values, " or "))
		}
		*at = to
		return nil
	}}
}

// yesNo is a knob whose yes is stored as yes.
func yesNo(name, what string, at *bool, yes bool) knob {
	return knob{name: name, values: "yes or no, " + what, get: func() string {
		if *at == yes {
			return "yes"
		}
		return "no"
	}, set: func(to string) error {
		if to != "yes" && to != "no" {
			return sorryf("%s is yes or no", name)
		}
		*at = (to == "yes") == yes
		return nil
	}}
}

func percent(name string, get func() float64, set func(float64)) knob {
	return knob{name: name, values: "percent of your week", get: func() string { return fmt.Sprintf("%g", get()) }, set: func(to string) error {
		n, err := strconv.ParseFloat(strings.TrimSuffix(to, "%"), 64)
		if err != nil || !(n >= 0 && n <= 100) {
			return sorryf("%s is a percent from 0 to 100", name)
		}
		set(n)
		return nil
	}}
}

func several(name, values string, at *[]string) knob {
	return knob{name: name, values: values, get: func() string {
		if len(*at) == 0 {
			return "none"
		}
		return strings.Join(*at, ",")
	}, set: func(to string) error {
		*at = []string{}
		if to != "none" {
			*at = strings.Split(to, ",")
		}
		return nil
	}}
}

func (s *Settings) knobs() []knob {
	var lend []knob
	for _, name := range agentNames {
		if lends(name) {
			lend = append(lend, percent("lend."+name, func() float64 { return s.Lend[name] }, func(n float64) { s.Lend[name] = n }))
		}
	}
	return slices.Concat([]knob{
		several("order", "your agents, first to last: "+strings.Join(agentNames, ","), &s.Order),
		yesNo("own-first", "for going on with another agent of mine before a teammate is asked", &s.OwnFirst, true),
		choice("when-out", &s.WhenOut, "ask", "send"),
		choice("when-limit", &s.WhenLimit, "week", "any"),
		choice("when-back", &s.WhenBack, "ask", "put"),
		choice("when-reset", &s.WhenReset, "ask", "continue"),
	}, lend, []knob{
		yesNo("awake", "for keeping this computer awake while it is plugged in", &s.Awake, true),
		yesNo("updates", "for updating herdctrl by itself, when nothing runs and nobody looks at it", &s.AskUpdate, false),
		yesNo("tell-errors", "for telling herdctrl.com which kinds of errors happen here, without any text", &s.Tell, true),
		several("never", "Claude models that teammates may not use: "+strings.Join(claudeModels, ",")+", or none", &s.Never),
	})
}

func (r *Rule) knobs() []knob {
	return []knob{
		choice("offer", &r.Offer, "ask", "start", "never"),
		percent("percent", func() float64 { return r.Percent }, func(n float64) { r.Percent = n }),
		choice("per", &r.Per, "week", "day"),
		choice("when", &r.When, "any", "weekends", "last-day"),
		yesNo("auto", "for my tasks that go by themselves", &r.Skip, false),
	}
}

func turn(knobs []knob, words []string) error {
	for _, word := range words {
		name, to, ok := strings.Cut(word, "=")
		i := slices.IndexFunc(knobs, func(k knob) bool { return k.name == name })
		if !ok || i < 0 {
			return sorryf("%q changes nothing. Write it like %s=%s", word, knobs[0].name, knobs[0].get())
		}
		if err := knobs[i].set(to); err != nil {
			return err
		}
	}
	return nil
}

func printKnobs(knobs []knob) {
	for _, k := range knobs {
		fmt.Printf("%-24s %s\n", k.name+"="+k.get(), k.values)
	}
}

func (a *app) setSettings(words []string) error {
	done, err := a.change()
	if err != nil {
		return err
	}
	defer done()
	before := a.settings
	if err := turn(a.settings.knobs(), words); err != nil {
		return err
	}
	if err := a.settings.check(); err != nil {
		return err
	}
	if before.WhenOut != "send" && a.settings.WhenOut == "send" && !a.ask("Send my tasks to teammates by themselves from now on, without showing me first what goes?", nil) ||
		before.WhenBack != "put" && a.settings.WhenBack == "put" && !a.ask("Put what teammates' agents wrote into my files by itself from now on, without showing me first what changes? My agent can then run it.", nil) {
		return sorry("nothing changed")
	}
	if len(words) > 0 {
		err = a.saveSettings()
	}
	if err == nil {
		printKnobs(a.settings.knobs())
	}
	return err
}

func (a *app) setRule(name string, words []string) error {
	done, err := a.change()
	if err != nil {
		return err
	}
	defer done()
	p, err := a.person(name)
	if err != nil {
		return err
	}
	before := p.Rule.Offer
	if err := turn(p.Rule.knobs(), words); err != nil {
		return err
	}
	if !p.Rule.valid() {
		return sorry("percent is from 1 to 100. To lend nothing, use offer=never")
	}
	if before != "start" && p.Rule.Offer == "start" { // Any agent can run a command with --yes.
		return sorry("only you can let their tasks start by themselves, in the app under People")
	}
	if len(words) > 0 {
		err = a.savePeople()
	}
	if err == nil {
		fmt.Printf("What you offer %s:\n", name)
		printKnobs(p.Rule.knobs())
	}
	return err
}
