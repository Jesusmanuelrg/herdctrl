# The herdctrl guide

Every detail of using herdctrl. The [README](../README.md) is the short version, and [DESIGN.md](DESIGN.md) says how it works inside.

## Install

[INSTALL.md](INSTALL.md) takes you from nothing to a first task, and says how to update and remove herdctrl.

- On Linux, herdctrl opens `$TERMINAL` to take a task, or the first of `x-terminal-emulator`, `gnome-terminal`, `konsole` and `xterm`.
- On Windows, herdctrl needs `claude.exe` itself, from Claude Code's own installer. For Codex installed with npm, it finds the `codex.exe` inside the package. Your files in `%USERPROFILE%\.herdctrl` are readable only by you and the system.
- When Antigravity's `agy` or Meta's Muse Code runs out, a teammate's Claude or Codex can finish its task. From Antigravity that is the last task of each folder. For Muse, sign in with `muse login` first. herdctrl needs a Muse plan, because a Meta API key has no weekly limit to read.

## Start

1. Press **Continue with GitHub**. Your browser opens herdctrl's site, which asks GitHub who you are and sends you back. From then on herdctrl's line tells the people you work with that your key is yours. It never sees a GitHub login, and puts nothing on your account.
2. Look at your plans, and say who pays when herdctrl can't tell. More about that is under [Several accounts](#several-accounts). Then switch on the projects herdctrl may look at. It found them in your recent agent sessions, by owner. **Everything**, or one owner, also adds the projects you start there later. Adding a project shares nothing.
3. herdctrl lists who can push to your projects, by owner. Press **Invite** next to a person, or type a part of their name or GitHub name. While you type, herdctrl looks among them, in your organizations and on all of GitHub. The invitation covers the projects of that owner that you can both push to, and nothing else.
4. Their herdctrl shows it once they continue with GitHub too, and they press **Accept**. Nobody compares codes: GitHub confirms both of you.

For a project that is not on GitHub, or for someone without GitHub, send a link: **People**, **Invite**, **A friend**, **Make a link instead**. It can also cover a whole owner, such as `github.com/acme`. They open it on a Mac, or paste it in the same place, or run `herdctrl join <link>`. It works once, for 7 days. If one of you is not signed in with GitHub, both of you see a short code of the key that joined. Compare it over a chat.

**Settings**, **Sign out** makes herdctrl forget who you are on GitHub. The people you work with stay. With [several computers](#several-computers), only this one is signed out.

herdctrl puts nothing on your GitHub profile. An older version made a public gist with your key. This one deletes it once everyone you work with can check your key over the line. Invitations and tasks travel over the line, sealed, or as hidden refs in the project itself when one of you is not on it. Those refs are not branches, and herdctrl deletes them when they are over. Whoever can read the project can list them, but only the person a task is for can open it. [Removing herdctrl](INSTALL.md#remove) deletes all of it, except the note that a stolen computer of yours no longer counts.

A project is known by its `origin`, as host, owner and repo. Tasks go to a person, and come from them, only in projects inside one of their places. Everything else stays just yours, and so does a project whose `origin` is not on a git host.

## Several computers

You are one person on all of your computers. Install herdctrl on the second one and press **Continue with GitHub**. It shows a code. Your first computer says that a new one wants to join. Type the code there and press **Approve**. Your people, groups and rules then come to the new one by themselves, and what you change on one shows up on the other. Projects and agents stay each computer's own.

- **Who takes a task.** A teammate's task goes to whichever of your computers is on and can do it, and only one does it. What you lend counts over all of them.
- **Where you see them.** **Settings**, **My computers** shows each one, its agents and whether it is there now. Press one to give it a name or to remove it. A computer that you removed is signed out and needs your yes again. It still has your key, and with that it could pass tasks as you through a project it can push to. So before you sell it or give it away, [remove herdctrl](INSTALL.md#remove) on it. If that is too late, choose **Start over**, as for one that was stolen.
- **You don't have the other one any more?** Choose **I don't have it any more** under the code. If one was stolen, open it under **My computers** on a computer that you still have, and choose **My other computer was stolen**. Both sign out all others, and the people you work with have to connect with you again. If someone's herdctrl can't tell that it is you, it asks them whether you are the person they know, and stops your old computer until they answer. Tell them at once: until their herdctrl hears of it, over the line or from a project you share, whoever has the old computer can still work with them. Someone with an older herdctrl who is not on the line has to remove you by hand. Also sign that computer out of your git host, so that it can't push to your projects. If you have a cloud machine, your dashboard asks you to link it again too.
- **You had other people on the new computer?** herdctrl names them, so that you can invite them again. Everything it had is still in a folder `before-` with the date, in `~/.herdctrl`.

## Several accounts

You can have several Claude and Codex accounts on one computer. **Settings**, **My accounts**, **Add** opens the agent's own sign-in in your browser. Your other accounts stay signed in, because each one has its own folder. herdctrl never reads or keeps a login.

- **Yours or your company's.** The agent says what kind of plan it is. A Pro, Max or Plus plan is yours. A Team, Enterprise or Business plan is your company's, and when herdctrl can't tell which company, it asks. Until you answer, that account does nothing by itself. A plan that your company claimed can't be made yours.
- **Which one goes first.** In your own projects your own accounts go first, in your order. In a company's project only that company's accounts work. A company can allow more on its page: your own accounts and friends on its projects, or a part of its plans for your own projects.
- **Where you see it.** **What gets used** shows the order for each project, and what is left out and by whom.
- **An account can rest.** When Anthropic or OpenAI objects to an account, for example puts it on hold, wants to know that it is you, or keeps saying no, herdctrl stops the teammate's task on it and starts nothing else there. The account shows as **Rests**, with what they said and what you can do. Press **Go on** when that is settled. Your teammate only sees that the task did not work out, and the same task goes to no other account of yours. Your cloud machine leaves that account alone too. herdctrl listens only to the agent's own reports, so no task can bring this about by printing such words.
- **Without a connection** the last rules count. A company that herdctrl never heard from gets the strictest ones.

## What happens when you run out

A person finishes it:

1. herdctrl notices that your session stopped at its usage limit, and tells you.
2. You choose a teammate, read exactly what will be sent, and send it.
3. They get a notification, look at the task, and take it or say not now. If they say no, you can ask the next person.
4. Their agent works in a separate copy in their terminal, with permission questions. It first writes what it understood and waits for them. They see what goes back before it goes.
5. You look at the result and put it in your files. Nothing is committed for you.
6. After your limit resets, your own session continues from the result.

While their agent works, herdctrl saves what is done about every 2 minutes and sends it to you, sealed. If their computer sleeps, closes or breaks, press **See what's done**, or run `herdctrl back <id>`. You see what is saved, and after your yes it goes into your files like a result. That ends the task for them and stops their agent. herdctrl never does this by itself. It shows when it last saved. An old save can mean that their agent changed nothing, or that their computer is off. Both of you need a version with saves.

You can also take a task back without what is done until its result arrives, and they can give it back. If you changed the same files in the meantime, herdctrl touches nothing and puts the result on the branch `herdctrl-result/<id>`.

**Your own other plans.** herdctrl does not use them unless you switch on **Settings**, **Use my own other plans first**. Then the next agent in your order with usage left goes on in the same checkout, in your terminal, and a person is asked only when all are out. Antigravity's `agy` and Muse can do that too. One stop is handed over once, also after a restart. Only the newest stop of a checkout goes on, so that two agents never work in it by themselves.

## Autopilot

With Autopilot a task goes out, runs, and comes back while nobody is there. It has two sides, and both are off at first.

**Your tasks.** **Settings**, **Autopilot** switches three things on together, and you can also choose each one under **When I run out**:

1. After a weekly limit, your task goes to a teammate without showing you first what goes. Under **When I run out** you can choose the five-hour limit too. Then a task also goes when that reset is more than an hour away.
2. The result goes into your files without showing you first. If you changed the same files, or it touches something that can run programs by itself, it waits on a branch and herdctrl tells you. If it changes `.gitignore` or the instructions of an agent, such as `CLAUDE.md` or `AGENTS.md`, it waits until you look. It also waits when the person has replaced the computer that it came from. Then it can only go on a branch, and only after you said yes. Do that before you connect with them again, because after that herdctrl can't open it.
3. After your reset, your newest session goes on, with the result. If nobody took the task, it comes back first. While a teammate has a task of this project, your session waits and herdctrl tells you.

**Their tasks.** Under **People**, choose one person, and **on its own** after "Help". Their tasks then run on your computer up to the share you give them. You see each one while it runs, and can press **Stop**. It also stops when you choose something else for that person. A share that you change counts from the next start. Only you can switch this on, in the app, and no command can. It needs Claude Code 2.1.354 or Codex 0.179.0, or later. On Windows nothing of a teammate starts by itself, because we have not proven a sandbox there.

**Questions.** If the agent needs a decision from the sender, the task stops and the question appears in the sender's herdctrl. They press **Answer**, and it goes on within about a minute. An answer is only text. It can never allow the agent more on your computer. Whatever would normally ask you for permission is refused.

**Odd tasks.** herdctrl looks at each task before an agent does. One that asks for logins, for signing in or out, for something that could cost you your account, for harm to others or for things on your computer never starts by itself, and neither does one with hidden characters. It waits under **Look at this first**, and you decide. Your cloud machine says no to it, and the sender reads why. That is a net for what is plain to see. The sandbox is what holds.

**Your computer** must be on, with herdctrl open. The screen can be locked. While a task runs it does not fall asleep on its own, and **Help others while I'm away too** does the same while it waits, when it is plugged in. A closed laptop lid still puts it to sleep. If it does sleep, the task goes on when it wakes up, unless the sender took it back in the meantime.

Before you switch it on:

- **Their code runs on your computer.** It runs in a separate copy without network. Your home folder, your projects, other disks and the folder where Linux programs keep logins while you are signed in (`/run/user`) are closed to it, except the tools and downloaded packages that builds need. A tool folder that is a link, such as `~/.nvm` to another disk, opens where it leads, unless that is in your home folder or a project of yours. On Windows, drives other than the one with your home folder stay readable, apart from your projects. It can read the rest of the computer, such as installed programs and the system's temporary folder, and Codex can also write in that folder. So keep nothing private there. The sandbox of Claude Code or Codex is what holds it, and Anthropic says that Claude Code's sandbox is no complete wall. So choose only people you would give your unlocked computer to.
- **Unread code comes into your files.** Your own agent may then run it, for example with the tests, and with the permissions that you gave it.
- **Your plan's terms may not allow it.** Claude and Codex plans are for one person's own use. No page we found rules on this way of working. Ask before a company relies on it.
- Your own agent can still stop at a question of its own while you are away. herdctrl does not answer it for you.

## Ask your agent

Switch on **Settings**, **Ask my agent for it**, or run `herdctrl skill on`. That adds a small skill to Claude Code and Codex, and no hooks. In your next session you can say:

- "I have 10% left, push this to Jan." Your agent writes what is done and what is left, shows you what goes, and sends it. If you say "just send it", it does not ask first.
- "Pass this on." It goes to the first person your rules allow.
- "What is open?" or "Is my task back?"
- "Let Ana use 20% of my week, only on weekends."

If your agent also has other tools for messages, say "with herdctrl".

When someone does not help in this project, naming them still works, for that one task. Your rules stay as they are, and so do theirs: they see it only if they work with you in that project, and never spend more than they offer you.

Your agent asks before it runs these commands if your own settings make it ask before others. To take the skill away, switch it off or run `herdctrl skill off`.

## What you decide

![Your people in their groups, and what each may use](art/people.png)

| Under | You choose |
|---|---|
| People, for each person | Whether I help them after my yes, on its own, or never. How much of my week they may use, in total or per day. Any time, weekends, or the last day before my reset |
| Projects, for each owner | Who can help. That covers all projects of the owner, also later ones |
| Projects, for each project | The same people as the rest of the owner, or people I choose |
| People | Groups, such as "Studio". Adding a group to an owner or project lets everyone in it help there. A person can be in several, and a group changes nothing else |
| Settings | Whether my own other plans go first: no at first. Whether my tasks wait for me or go by themselves. Whether they go only after a weekly limit or after a five-hour one too. Whether a result waits for my yes. Whether this computer stays awake. Whether herdctrl's site hears which kinds of errors happen here: no at first. Whether my session goes on by itself after the reset. The order of my agents. The most of each agent's week I lend to everyone together: Claude Code 30% and Codex 25% at first. Which Claude models teammates may use: all except Fable at first |

A teammate's task runs on the first agent in my order with room left in what I lend and in my week. On Claude it keeps the model it began with, if I allow that one. Antigravity and Muse never run a teammate's task, because the terms of Google and Meta forbid sharing what a plan gives.

A teammate's task starts by itself only for a person you chose that for.

If herdctrl cannot read your usage, your rules still hold, but it asks you before it starts a task that it cannot measure. If it loses the reading during a task, it stops that task.

## How herdctrl knows your usage

It asks the agents you already have. `claude -p "/usage"`, Codex's own app server, `agy usage --json` and `muse usage --json` report how much of the week is used and when it resets, and all but Claude also report their five hours. For Antigravity it counts the Gemini models, because `agy` starts on one of them. Asking uses none of it, and herdctrl adds no hooks and never sees your login.

Muse gives no numbers until you use it, so herdctrl then shows it as **Ready** and not as a percent. With your own other plans first, it can still go on with a task.

## Muse and your code

On a Muse plan, contributor mode is on at first, and Meta may then train on what Muse reads. herdctrl always starts Muse with `--contributor-mode off`. That holds for the one session it starts and changes no setting of yours. If you open that session again yourself, or start Muse yourself, your own setting counts. Switched off, [your plan gives less](https://dev.meta.ai/docs/muse-code/subscriptions#turn-contributor-mode-on-or-off).

Muse asks once whether you trust a folder it does not know. herdctrl leaves that answer to you.

It checks every 10 minutes, and every minute while a teammate's task runs. At the limit you set, it stops that task and offers to send back what is done. Two things to know:

- The numbers are whole percents, and up to a minute can pass. A task can go slightly over.
- They cover everything you run. Your own work at the same time counts against the teammate's share, so a task can stop early.

## What is sent

- Your requests, the agent's last messages and actions, your note, and the changes since the last commit on the remote. Untracked files are included, ignored files are not.
- Files that look like secrets or hold one, files over 5 MB, images and other binaries over 1 MB, and unknown binaries stay behind and are listed. Keys, tokens and passwords in the message become `[redacted]`.
- When you do a task for someone, what is done goes to them while it runs, before you read it. The same files stay behind, also one that you named with `--include`. At the end you still see what goes back.
- Very large changes, about 20 MB in all, are refused before anything is sent. Push what is ready first.
- If a harmless file is held back, press "Send it too" next to it, or add `--include <path>` to the command.
- The patterns cannot find every secret. Read what herdctrl shows you.

A herdctrl from its site asks there every four hours whether there is a new version, and sends nothing about you with that. When this computer is linked with herdctrl's site, each request to it says which version of herdctrl asks, and whether this is a Mac, Linux or Windows. **Settings**, **Tell us when something breaks** is off until you switch it on. Then herdctrl also sends, at most once an hour, which kinds of errors happened here and how often. A kind is one word of a short list, such as "git failed" or "the terminal did not open", which you can read in [check/faults.go](../check/faults.go). The words of the error, paths, names and tasks never go along. Switching it off deletes what was not sent yet.

Anyone who can read the remote can see that `refs/herdctrl/<id>` exists and when, with `git ls-remote`. They cannot see what is in it. It is no branch, so it shows up nowhere else. herdctrl deletes it when the result is in your files, or when you are done with the result branch.

Only connect people you trust. Their task tells your agent what to do, in a separate copy of the project:

- Claude runs with herdctrl's settings only, not yours, so a command you allow for your own work is not allowed for theirs. It asks before it runs commands or edits files. Each command runs in Claude's sandbox: it reads nothing in your home folder but the copy and the tools that builds need, such as `~/.cargo/bin`, writes only in the copy and not in its git settings, and has no network. If the sandbox cannot start, Claude does not start. On Linux the sandbox needs `bubblewrap` and `socat`. On Windows Claude has no sandbox, so for a teammate's task it can read and edit the copy but run no commands.
- Codex works inside its own sandbox. It reads nothing in your home folder but the copy and the tools that builds need. It writes only in the copy and in temporary folders, not in `.git`, and has no network. It asks before it runs commands, and before one leaves the sandbox. It does not start when `.git`, `.codex` or `.agents` in the copy is a link out of it, and on Linux not when one is a link at all.
- Of your environment variables, only those reach them that an agent or a build needs, and those that hold a folder, a small number or a word like `true`. So a variable of your own can be missing in their task. What looks like a login never reaches them. If Claude itself signs in with one, such as `ANTHROPIC_API_KEY`, git does not work in the copy, and on Linux the task does not start, because Claude's sandbox then leaves other disks open. A proxy address with a password in it stops the task before it starts.
- herdctrl never sends back its own key or the secret of an invitation, in any form. Only the note that the agent wrote for your teammate, its question, the changes and how much was used go back. What the agent printed, its commands and the folders of your computer stay here. Read what goes back at the end before it goes.

A result that changes files which can run programs by themselves, such as `.claude/`, `.codex/`, `.mcp.json`, `.vscode/`, git hooks, `.gitattributes`, `.envrc` or CI, that git ignores here, or that adds or changes a link, never goes into your files. It goes on the local branch `herdctrl-result/<id>`, and no session goes on by itself after it. herdctrl lists every file a result touches before you take it.

## Commands

| | |
|---|---|
| `herdctrl invite [place] --name <name>`, `herdctrl join <link>` | Invite someone to a place, or accept their link |
| `herdctrl invites` | Connect whoever answered, and list what is open |
| `herdctrl same <new name> <old name>` | Say that someone who joined is a person you know, with a new computer. With `no` after it, they are two people |
| `herdctrl me [name]` | Set your name, and show it with your key |
| `herdctrl share <name> [place]`, `herdctrl unshare <name> <place>` | Work with them in a place, or stop. Without a place, the project of this checkout |
| `herdctrl tasks` | What is open, who has it, and what you can do next. herdctrl must be running |
| `herdctrl pass [name]` | Send the newest session of this project, at any time. Without a name, to the first person your rules allow. `--note`, `--session <id>`, and `--once` for someone who does not help in this project |
| `herdctrl rule <name> [percent=20 when=weekends]` | Show or change what you offer one person |
| `herdctrl settings [lend.claude=40]` | Show or change your settings |
| `herdctrl skill on`, `herdctrl skill off` | Let Claude Code and Codex run these commands when you tell them to |
| `herdctrl take [id]` | Take a task. Again to resume it. `--with claude` or `codex` |
| `herdctrl back [id]`, `herdctrl withdraw <id>` | Bring the result in, or take the task back. `back` with the ID of a task that a teammate still has shows what is saved, and after a yes takes the task back with it. `withdraw` takes it back without |
| `herdctrl reply <id> <text>` | Answer what a teammate's agent asks about your task |
| `herdctrl continue <id>` | Open your session with the result, or start your next agent on a task it goes on with |
| `herdctrl details` | Exactly what went wrong lately, to copy when you ask for help. No login or key is in it |
| `herdctrl usage` | How much of your week is used |
| `herdctrl app`, `herdctrl version` | Run the watcher and open its page, or print the version |

Everything herdctrl keeps is in `~/.herdctrl`. Set `HERDCTRL_HOME` to use another folder. Copies of tasks you took stay in `~/.herdctrl/work` until you delete them, so no work is ever lost.

## For a company

- **Read your plan's terms first.** Each person works with their own agent on their own login, and without Autopilot nothing runs without them. Still, Anthropic's Team plan page says usage limits "can't be transferred or shared between team members". No page we found rules on this way of working, so ask your account contact if you need certainty. [DESIGN.md](DESIGN.md) has the quotes.
- **[Install it for a team](INSTALL.md#install-it-for-a-team)** has the ways to give everyone the same version.
- **The git remote must accept pushes to `refs/herdctrl/*`**, with unsigned commits by `herdctrl@localhost`. GitHub does. Its rules for branch names, signed commits and emails cover branches and tags, so they do not stop them. Its push rules, which limit file paths, types and sizes, do count. We have not tried GitLab, Bitbucket or a server of your own.
- **Everyone needs push access** to the projects they share.
