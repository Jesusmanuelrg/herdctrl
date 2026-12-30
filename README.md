![Three sheep on green hills, under the name herdctrl](docs/art/banner.png)

<p align="center">
  <a href="docs/INSTALL.md#mac"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/art/mac-dark.svg"><img src="docs/art/mac-light.svg" height="40" alt="macOS"></picture></a>
  <a href="docs/INSTALL.md#windows"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/art/windows-dark.svg"><img src="docs/art/windows-light.svg" height="40" alt="Windows"></picture></a>
  <a href="docs/INSTALL.md#linux"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/art/linux-dark.svg"><img src="docs/art/linux-light.svg" height="40" alt="Linux"></picture></a>
</p>

<h3 align="center">When your coding agent runs out, a teammate's agent finishes the work.</h3>

<p align="center">Made with love by <a href="https://x.com/ironcarbs">@ironcarbs</a> and <a href="https://x.com/TheCreatorAbove">@TheCreatorAbove</a></p>

<p align="center">
  <a href="#get-it">Get it</a> &nbsp;·&nbsp;
  <a href="#how-it-goes">How it goes</a> &nbsp;·&nbsp;
  <a href="#the-fence">Security</a> &nbsp;·&nbsp;
  <a href="docs/GUIDE.md">Guide</a> &nbsp;·&nbsp;
  <a href="docs/DESIGN.md">Design</a>
</p>

<br>

It is 4 PM. Claude Code is two thirds of the way through your checkout page, and it stops. *You've hit your limit. Resets Thursday.*

Jan's Claude, two desks away, has most of its week left. But the task lives in *your* session: what you asked for, what was tried, the half-changed files. So you wait, or you explain it all again.

**herdctrl hands the task to Jan.** Their agent starts where yours stopped, and the finished work comes back into your files.


<br>

## How it goes

### 1. You run out, and someone you trust takes it

Your agent stops at its limit, and herdctrl asks who should finish the task. You read exactly what goes before it goes. Or switch that off, and it asks your teammates in order by itself. You choose if that happens only after a weekly limit, or after a five-hour one too.

![A task ready to send to Ben: what you want, where it stopped, the files that go, and the secret that stays](docs/art/pass.png)

### 2. It comes home

Jan looks at it and takes it. Their own agent finishes it, on their own login, in a separate copy. You read what changed, and put it in your files. When your limit resets, your session goes on from there.

![Ben finished it: what they understood, what changed, and the files it changes](docs/art/back.png)

### Or switch on Autopilot

Then nobody has to press anything. Your task goes to a teammate, starts on their computer, comes back into your files, and your session goes on after the reset. If their agent needs a decision, the question reaches you in the app and you answer it there.

It is off at first. You switch on your side, and each teammate chooses whose tasks may start on theirs. [Read this before you do](docs/GUIDE.md#autopilot).

<br>

## What makes it different

**Only the two of you can open a task.** It is sealed on your computer. It travels over our line when you both signed in, and we cannot open it. Without that it goes through your project's own git remote, with no server of ours. It is no branch, and it is deleted afterwards.

**Sealed for the long run.** Someone could copy a sealed task today and wait for a quantum computer. So herdctrl seals with X25519 and `sntrup761` together, the post-quantum scheme that OpenSSH made its default in 2022. [How it works](docs/DESIGN.md#sealing-against-quantum-computers).

**Nobody shares a login.** Everyone works with their own agent on their own account. herdctrl never sees anyone's agent login.

**You lend what you like.** Say "Jan can use up to 10% of my week, on weekends". At 10% the task stops, and what is done can go back.

**No hooks, no plugins.** It reads the session files your agents already write, and changes nothing in their setup.

**People come from GitHub.** See who already works on your projects and press Invite. They press Accept.

A task that began on **Claude Code**, **Codex**, **Antigravity** or **Muse Code** can go to someone else, and their **Claude Code** or **Codex** finishes it. **Muse Code** and **Antigravity** never work for someone else, because their terms do not allow it.

<br>

## Get it

**[Download it from herdctrl.com](https://herdctrl.com/get)** for a Mac, Windows or Linux. It is free, and it keeps itself up to date.

Then herdctrl opens, and you sign in with GitHub, switch on your projects and invite someone. You need git, and Claude Code or Codex with you signed in.

It runs on your computers, and so do the agents. There is nothing else to set up. On a second computer, sign in and approve it from the first: [your people and rules come along](docs/GUIDE.md#several-computers).

### Or build it yourself

You also need [Go](https://go.dev/dl/).

```sh
git clone https://github.com/Jesusmanuelrg/herdctrl.git
cd herdctrl
./install.sh
```

That is the whole install on a **Mac** or **Linux**. On **Windows**, the last line is `powershell -ExecutionPolicy Bypass -File install.ps1`.

To update one that you built, run `git pull` and the last line again.

[**The install guide**](docs/INSTALL.md) goes step by step to your first task. It also has installers for a team, and help when something does not work.

<br>

## The fence

A teammate's task tells *your* agent what to do. So there is a fence around it.

- **You decide who.** A teammate's task waits for your yes, unless you said that this person's tasks may start by themselves.
- **It works in a separate copy**, not in your folder, and asks before it does more than its sandbox allows. With nobody there, the answer is always no.
- **It is shut in.** Commands run in the agent's own sandbox, with no network and no view of your logins. On Windows, Claude has no sandbox, so there it runs no commands at all.
- **Secrets stay home.** Files that look like keys or passwords are held back and listed, and secrets in the text become `[redacted]`. No filter finds everything, so read what goes. If you let tasks go by themselves, you don't see them first.
- **Nothing slips into your files.** A result that touches hooks, CI or agent settings goes on a branch of its own for you to look at.

Only connect people you trust. One of the sheep up there isn't a sheep.

> [!IMPORTANT]
> Read your plan's terms before you use this in a company. Anthropic's Team plan page says that usage limits can't be transferred or shared between team members. herdctrl moves the *work* and not the limits, but no page we found rules on that. With Autopilot no person takes the task, which is further from what the terms describe. The quotes are in [DESIGN.md](docs/DESIGN.md#left-out-on-purpose).

<br>

## Look inside

One Go program, one page, and a small Swift window for the Mac.

```sh
go test ./...           # everything, with stand-in agents
scripts/check.sh        # the full check before a release
```

[**The guide**](docs/GUIDE.md) has every setting and command. [**The design**](docs/DESIGN.md) says how it works, and what was left out on purpose.

Want to help? [**Contributing**](CONTRIBUTING.md) says how: open an issue, wait until it is assigned to you, then send a pull request.

<br>

[MIT licence](LICENSE), by Jesus Remon and Jan Carbonell. herdctrl also contains [code from the Go project](THIRD_PARTY_LICENSES).

<br>

<p align="center"><sub>Mind the wolf.</sub></p>
