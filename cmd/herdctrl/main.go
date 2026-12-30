// herdctrl hands one unfinished agent task to a trusted teammate and brings the result back.
package main

import (
	"cmp"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"slices"
	"strings"
	"time"
	"unicode"

	"herdctrl/internal/check"
)

const usage = `herdctrl hands an unfinished agent task to a teammate and brings the result back.

  herdctrl invite [place]         make a link that connects one teammate to you in
                                  a place: an owner such as github.com/acme, or one
                                  project. Without a place, this project's owner
      --name <name>               whom it is for, to know it again later
  herdctrl join <link>            accept an invitation, in your checkout of its project
  herdctrl invites                connect whoever answered, and list what is open
  herdctrl me [name]              set your name, and print it with your key
  herdctrl share <name> [place]   work with them in a place: an owner such as
                                  github.com/acme, or one project. Without a
                                  place, this checkout's project
  herdctrl unshare <name> <place> stop working with them there
  herdctrl same <new> <old> [no]  say that someone who joined is a person you know,
                                  with a new computer, or that they are two people
  herdctrl tasks                  list what is open, and what you can do about it
  herdctrl pass [name]            send the newest session of this checkout, at any
                                  time. Without a name, to the first person your
                                  rules allow
      --once                      to someone who does not help in this project,
                                  for this task only
      --session <id>              send this session instead
      --note <text>               add a note for your teammate
  herdctrl take [id]              finish a task that was sent to you
      --with claude|codex         choose the agent
  herdctrl back [id]              bring the result into your files. With the ID of a
                                  task that a teammate still has, take it back with
                                  what is saved so far
      --accepted <digest>         yes to the result that an earlier back showed
  herdctrl continue <id>          go on in your own session, from the result
  herdctrl reply <id> <text>      answer what a teammate's agent asks about your task
  herdctrl withdraw <id>          take back a task that nobody finished, without
                                  what is saved so far
  herdctrl rule <name> [x=y]      show or change what you offer one person
  herdctrl settings [x=y]         show or change your settings
  herdctrl skill on|off           let Claude Code and Codex do all this when you
                                  tell them to
  herdctrl details                show exactly what went wrong lately, to copy when
                                  you ask for help. No login or key is in it
  herdctrl usage                  show how much of your week is used
  herdctrl app                    run the watcher and its settings page
  herdctrl uninstall              take your key off GitHub, your invitations and
                                  tasks off the remotes and the skill from your
                                  agents, and delete herdctrl's own folder
      --keep                      leave your key, people and copies of tasks
  herdctrl version                print the version

pass and take leave out files that look like secrets. After checking one, add
--include <path> to send it anyway.

--yes answers yes to every question, except that of back.
`

type paths []string

func (p *paths) String() string { return strings.Join(*p, " ") }

func (p *paths) Set(path string) error {
	*p = append(*p, path)
	return nil
}

func main() {
	defer func() {
		if broke := recover(); broke != nil {
			complain(crashed(broke))
			os.Exit(2)
		}
	}()
	if err := run(os.Args[1:]); err != nil {
		complain(err)
		if errors.Is(err, errOption) {
			os.Exit(2)
		}
		os.Exit(1)
	}
}

// complain says what went wrong. Its last line is what the app and the scripts read.
func complain(err error) {
	home, _ := ownHome()
	text := explain(home, err)
	if info, bad := os.Stderr.Stat(); bad == nil && info.Mode()&os.ModeCharDevice != 0 && exists(home) && exactly(home, err) != "" {
		fmt.Fprintln(os.Stderr, "herdctrl details shows exactly what happened, for when you ask for help.")
	}
	fmt.Fprintln(os.Stderr, "herdctrl:", text)
}

// crashed is an error of herdctrl itself, with the place where it broke.
func crashed(broke any) error {
	return as(check.Crash, fmt.Errorf("herdctrl crashed: %v\n%s", broke, debug.Stack()))
}

var errOption = errors.New("an option that is not right")

// wrongOption says which one, as Go's own words for it say it.
func wrongOption(err error) error {
	said := err.Error()
	if name, ok := strings.CutPrefix(said, "flag provided but not defined: -"); ok {
		return sorryAs(errOption, "there is no option --"+name+". herdctrl help lists them")
	} else if name, ok := strings.CutPrefix(said, "flag needs an argument: -"); ok {
		return sorryAs(errOption, "--"+name+" needs something after it. herdctrl help says what")
	}
	return sorryAs(errOption, "one of these options is not right. herdctrl help lists them")
}

func run(args []string) (err error) {
	if len(args) == 0 || slices.Contains([]string{"help", "-h", "--help"}, args[0]) {
		fmt.Print(usage)
		return nil
	}
	flags := flag.NewFlagSet("herdctrl", flag.ContinueOnError)
	flags.Usage = func() {}
	flags.SetOutput(io.Discard)
	yes := flags.Bool("yes", false, "")
	session := flags.String("session", "", "")
	note := flags.String("note", "", "")
	once := flags.Bool("once", false, "")
	accepted := flags.String("accepted", "", "")
	open := flags.Bool("open", true, "")
	auto := flags.Bool("auto", false, "")
	with := flags.String("with", "", "")
	keep := flags.Bool("keep", false, "")
	onlyCheck := flags.Bool("check", false, "")
	label := flags.String("name", "", "")
	var include paths
	flags.Var(&include, "include", "")
	words, err := parse(flags, args[1:])
	if errors.Is(err, flag.ErrHelp) {
		fmt.Print(usage)
		return nil
	} else if err != nil {
		return wrongOption(err)
	}
	rest := append(words, "", "", "")
	if args[0] == "version" {
		fmt.Println("herdctrl", version)
		return nil
	}
	a, err := load(*yes)
	if err != nil {
		return err
	}
	if args[0] != "uninstall" { // It leaves nothing behind.
		defer func() {
			if broke := recover(); broke != nil {
				a.notes(crashed(broke), time.Now())
				panic(broke)
			}
			a.notes(err, time.Now())
		}()
	}
	switch args[0] {
	case "me":
		return a.setName(rest[0])
	case "invite":
		inv, link, err := a.invite(".", rest[0], *label, "")
		if err == nil {
			fmt.Printf("Send this link to %s, over a chat where you know it is them. It works once, until %s:\n\n  %s\n\nWhen they accept it, you work together in %s.\n",
				cmp.Or(inv.Label, "your teammate"), when(inv.Expires), link, inv.Place)
		}
		return err
	case "join":
		return say(a.join(strings.Join(words, " "), "."))
	case "invites":
		return a.printInvites()
	case "share", "unshare":
		return say(a.share(rest[0], rest[1], args[0] == "share"))
	case "same":
		if rest[2] != "" && rest[2] != "no" {
			return sorry("say herdctrl same <new name> <old name>, with no after it when they are two people")
		}
		return a.samePerson(rest[1], rest[0], rest[2] == "")
	case "tasks":
		return a.tasks()
	case "rule":
		return a.setRule(rest[0], words[min(1, len(words)):])
	case "settings":
		return a.setSettings(words)
	case "skill":
		if rest[0] != "on" && rest[0] != "off" {
			return sorry("say herdctrl skill on, or herdctrl skill off")
		}
		return say(setSkill(rest[0] == "on"))
	case "pass":
		return a.pass(passing{".", rest[0], *session, *note, include, *once})
	case "take":
		return a.take(taking{id: rest[0], with: *with, accepted: *accepted, include: include, auto: *auto})
	case "back":
		return a.back(rest[0], *accepted)
	case "continue":
		return a.goOn(rest[0])
	case "reply":
		return say(a.reply(rest[0], strings.Join(words[min(1, len(words)):], " "), *accepted))
	case "withdraw":
		return say(a.withdraw(rest[0], ""))
	case "details":
		return a.printDetails()
	case "usage":
		return a.printUsage()
	case "uninstall":
		return a.printUninstall(*keep, *onlyCheck)
	case "app":
		return serve(a.home, *open)
	}
	return sorryf("unknown command %q\n\n%s", args[0], usage)
}

func say(said string, err error) error {
	if err == nil && said != "" {
		fmt.Println(said)
	}
	return err
}

// parse accepts flags before and after the other arguments.
func parse(flags *flag.FlagSet, args []string) ([]string, error) {
	var rest []string
	for {
		if err := flags.Parse(args); err != nil {
			return nil, err
		}
		if flags.NArg() == 0 {
			return rest, nil
		}
		rest, args = append(rest, flags.Arg(0)), flags.Args()[1:]
	}
}

// ask returns true only for a clear yes. With a patch, the person can read it before answering.
func (a *app) ask(question string, patch []byte) bool {
	if a.yes {
		return true
	}
	choices := "y/N"
	if len(patch) > 0 {
		choices = "y/N, or d to read the code changes"
	}
	for {
		fmt.Printf("\n%s [%s] ", question, choices)
		switch strings.ToLower(strings.TrimSpace(readLine())) {
		case "y", "yes":
			return true
		case "d":
			fmt.Println("\n" + marked(string(patch)))
		default:
			return false
		}
	}
}

// readLine takes one byte at a time, because the agent reads the same terminal next.
func readLine() string {
	var line []byte
	b := make([]byte, 1)
	for {
		n, err := os.Stdin.Read(b)
		if n == 1 && b[0] != '\n' {
			line = append(line, b[0])
		}
		if err != nil || n == 1 && b[0] == '\n' {
			return string(line)
		}
	}
}

// clean drops control and invisible characters, so text from someone else cannot drive the terminal.
func clean(s string) string { return sift(strings.ToValidUTF8(s, "?"), "") }

// marked shows where clean would drop something, so that text and code from someone else hide nothing.
func marked(s string) string {
	const mark = string(unicode.ReplacementChar)
	return sift(strings.ReplaceAll(strings.ToValidUTF8(s, mark), "\r\n", "\n"), mark)
}

func sift(s, mark string) string {
	var b strings.Builder
	b.Grow(len(s))
	emoji := false // An emoji can be several, joined by a character that is invisible anywhere else.
	for _, r := range s {
		switch {
		case r == '\n' || r == '\t' || r >= ' ' && r < 0x7f || emoji && (r == 0x200d || r == 0xfe0f):
			b.WriteRune(r)
		case unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector):
			b.WriteString(mark)
		default:
			b.WriteRune(r)
		}
		emoji = r >= 0x1f000 && r < 0x20000 || r >= 0x2190 && r < 0x2c00 || emoji && r == 0xfe0f
	}
	return b.String()
}

func when(t time.Time) string { return t.Local().Format("2 Jan 15:04") }
