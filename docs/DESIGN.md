# How herdctrl works

For people who change herdctrl. [GUIDE.md](GUIDE.md) says how to use it.

The program is in `cmd/herdctrl`, and files named here without a folder are there. `internal` has what it shares with herdctrl's site and the post-quantum part of its seal, `app` its page and the Mac app, and `skill` what agents read.

## Shape

Each person runs one watcher on their own computer. Between them is only the project's git remote, or the line when both linked a cloud (see "The cloud").

A hub was the first plan. It needs hosting, accounts and a second place that can leak. Both people can already push to the remote, so nothing new has to run. The line is such a hub, for people who want one, and nobody else depends on it.

Whatever takes boxes from one computer to another is a `carrier` (`carrier.go`): it finds a box, reads its files, makes one change or drops it. Git and the line are the two. `parcels` opens what each of them has and checks it in the same way, and everything above it asks the carrier of the task it has. A box stays with its carrier until it is over, so one task never lies in both. The rest of this section says how git does it.

One task for one person is one box, the ref `refs/herdctrl/<id>`. It is outside `refs/heads`, so it is no branch: rules for branches and tags do not look at it, and `git branch` and pull requests do not show it. It holds sealed files: `task`, `claim`, `saved`, `question`, `reply` and `result`. Every change is a push with `--force-with-lease` on the version that was read, so when two changes race, one of them fails and looks again. A sealed file holds at most 32 MB, and a larger one is neither sent nor read.

| State | On the remote |
|---|---|
| Asked | `task` |
| Taken, or declined | `task` and `claim`, and `saved` once something is done |
| Waiting for the sender's answer | `question` as well, and then `reply` |
| Back | `task`, `claim` and `result` |
| Taken back with what is done | The same, and `result` holds the last `saved` |
| Over, or withdrawn | Nothing |

Reading them leaves no ref in the project: the fetch goes through a temporary git folder. It is in herdctrl's own folder and not in the system's, where a task under Codex can write. A version before 1.3 used branches and does not see these boxes, so both people need 1.3.

Withdrawing deletes the box, and is refused once a result has arrived. The watcher withdraws only the version it looked at, so it never takes a task from someone who has just taken it. A result that comes too late fails to push, and the person who did it keeps their copy.

## Saves

A teammate's computer can sleep, close or die in the middle of a task. So while the agent runs, `app.save` in `save.go` puts what is done so far in the box about every 2 minutes, as `saved`. It is a `Result` of kind `saved`, made by the same `collect`, so the same files stay behind. Nobody reads it before it goes, so `--include` does not count for it. A line before the start says that it goes.

- **Only what is new.** Without a change there is no push, only a look at the box. So the time of the last save proves nothing about the computer, and `parcel.progress` names both reasons after 10 minutes. A heartbeat would need a push each time.
- **It never fails a task.** A save that does not arrive is tried again at the next turn. After a failed push `lookAgain` reads the box. If it is gone, given back or taken back, the agent stops and nothing more goes. If the sender only answered a question, or an earlier push arrived and its answer got lost, the work goes on from the new version.
- **Taking back what is done** is one push by the sender with the lease (`takeOver`). It moves the sealed bytes of `saved` to `result`. From there `bring` does the rest. The taker cannot go on with a box whose result is of kind `saved`, and their agent stops at its next save. A task that started by itself also stops at the watcher's next look.
- **Only a person does that.** The watcher never takes over. It also does not put a `result` of kind `saved` into the files by itself, because anyone who can push could move the bytes.
- Questions, replies and a task that is given back keep the save. With a result in the box there are no saves, because the sender already has one. `withdraw` discards the save, and so does the watcher when it passes on a task that was given back.
- **Versions 1.3.0 and 1.3.1** have no saves and ignore the file. With one of them, the sender can still send, answer, withdraw and bring results in. Its reply drops the save, and the next one brings it back. It ignores a `result` of kind `saved`. If the taker goes back to such a version after a take-over whose box is still there, it can go on and send a result. What the sender took is on their branch or in their files by then.

## Rules the code keeps

1. **Places.** A project's identity is its `origin` URL as configured, before any `insteadOf`: host, owner and repo, lowercase, without credentials, port or `.git`. `pass` refuses a person whose places do not cover the project, unless its sender says `--once`, the watcher passes on only to such people, and `parcels` ignores a task from someone whose places do not cover the checkout. So each side checks its own list. A group (`Settings.Groups`) lends its places to its people, and to nobody else. A project in `Settings.Own` ignores its owner's place, so only people added to that project count.
2. **Sealing** (`box.go`) takes three secrets: one from X25519, one from `sntrup761`, and one that the two people agreed on when they connected. HKDF-SHA-512 makes one key from them for each box, and ChaCha20-Poly1305 seals it. ID, sender, receiver and kind are inside and are checked against the box. A box from someone you are not connected to is ignored.
3. **The ID** is an HMAC of the task with the sender's key, so passing the same task twice sends it once.
4. **Passing changes nothing** in the sender's files, index, branch or stash. New git objects go to a temporary folder, so a withheld secret leaves no copy.
5. **The taker's agent** runs in `~/.herdctrl/work/<id>-<digest of the task>`, which has no remote. Another task under the same ID gets another copy. It asks for permission as usual, without MCP servers, plugins, hooks or the project's own settings, because those could allow commands without asking. Both sandboxes close the taker's projects, other disks, `/run/user` and the whole home folder except the copy and a list of tool folders (`fence` in `agent.go`). A tool folder that is a link opens with the place that it leads to, if nothing private is there (`mayOpen`), and the task's environment names that place, because Claude's sandbox on Linux shows no links in the home folder (`toolsAt`). So a login that herdctrl has never heard of is closed too, and one that comes while the task runs. The same holds for the folders of herdctrl and the agents when they lie somewhere else. Codex keeps its sandbox closed whatever the taker's own settings say, and because a path is closed, a command that the taker always allows does not leave it either. Of the environment, a task gets the variables that agents and builds need by name (`lentNames`), and others only when their value is a folder, a switch or a small number. A list of names that look like a login would miss one that nobody thought of. A patch that adds a link to something outside the project is refused.
6. **Bringing a result in** happens only if every file it touches is as it was sent. Otherwise it goes to a local branch. So does a result that changes a file that can run programs, under any name it has here: in other letters, behind a link, or in the folder of git's hooks (`runsCode` in `back.go`). A file that git ignores here is held too, because `git status` would not show it, and so is one named `HEAD`, which can make a folder look like a repo. The app names the box that the person looked at, and a newer one is not taken or brought in its place. So does `herdctrl back`: without a yes it prints the command with the digest of what it showed, and a bare `--yes` brings nothing in.
7. **Secrets stay.** `secrets.go` knows the key formats of common services, private keys, logins inside URLs, and any assignment or option whose name says password, secret, token or key. In text it replaces the value. A file that holds one stays behind whole, and so do files such as `.env` and `.npmrc`. Code that only names a secret, such as `os.Getenv("DB_PASSWORD")`, still goes. Patterns cannot find every secret, so the sender always sees what goes first.
8. **Every step can run again.** A crash loses no work. The taker's side records each sealed task it took. When someone puts an old one back on the remote without its claim, it does not run again (`replayed` in `take.go`). With its claim it looks like a task in progress. It runs only when the taker opens it, or when it started by itself here and is not over (`Taken.Alone`). `.claude/skills/verify-handoff` checks this for every order of steps, with a model of the hand-off. Run it after a change to the hand-off.
9. **herdctrl never reads or moves a login**, never sets `HOME`, and starts only the official `claude`, `codex` and `agy`. A teammate's task never starts `agy`: the rules leave it out, and the code that runs a teammate's task refuses it.

## Sealing against quantum computers

A task on a remote can be copied today and opened years later, when a quantum computer can break X25519. So each box also needs `sntrup761`, Streamlined NTRU Prime, which OpenSSH made its default in 2022 and still ships. It is no NIST standard, by choice. FrodoKEM was the other candidate. The Go library that has it has only the smallest size, without the protection that a key used many times needs.

- `internal/sntrup761/` is a port of OpenSSH's public domain C code. Its test compares every key, ciphertext and shared key with what that code gives, also for damaged input. Nobody outside has audited the port. X25519 is mixed in, so a mistake there leaves a box as strong as one with X25519 alone.
- A person's key file holds 32 random bytes, and both key pairs come from them. People, links and GitHub hold the SHA-256 of the public key, because the key itself has 1190 bytes. Whoever uses a public key checks it against that.
- X25519 alone would let a quantum computer make boxes in someone's name. The secret between two people closes that. It travels only inside the answer of the person who joins. It is a new one, unless the two already have one. It is in `~/.herdctrl/peers.json`, and never in a task, a result or the app's page.
- The first contact is the exception. An answer to a link needs the link's random bytes, so it is as safe as the chat that carried the link. An invitation to a GitHub account is confirmed by GitHub, over HTTPS, and there a quantum computer that works at that very moment could answer in someone's place.
- SHA-2 and SHAKE are still NIST's hashes, and `sntrup761` itself uses SHA-512.
- A box has no forward secrecy: whoever takes a person's key file and `peers.json` can open the boxes to them and from them that they copied before.

## Invitations

An invitation is a file in `~/.herdctrl/invites`: an ID, 32 random bytes, the place, the project as `host/owner/repo`, a label and an end, 7 days later. The link `herdctrl://join/<base64url>` carries the ID, the bytes, the place, the project, the end, my name, key and GitHub name, and the one account that can answer, if there is one. It also says when the line knew my key as I made it. Then someone on the line refuses the link once the line no longer knows that key, because the computer that made it may be stolen. An older herdctrl does not look at that.

1. Making an invitation pushes my public key to `refs/herdctrl/key-<id>`, or `refs/herdctrl/ask-<id>` when it is for a GitHub account. The person who joins finds their checkout of that project, reads the key there and checks it against the link. They push `refs/herdctrl/join-<id>`. It holds their public key, then a box to me with their name and the secret for every later box between us. The random bytes of the link are the third secret of this one box.
2. When my watcher looks at a project in the invitation's place, it reads that ref. It connects the person for the place only if the box opens, the invitation is still open, and the name is valid and the key not mine. Then it marks the invitation used and deletes both refs. A bad or late answer is deleted too. One for an invitation that is not mine stays.
3. A key that is already connected is the same person, so they get the place under the name they have. A new person whose name is taken here gets a number, such as `jan-2`. When nobody confirms the account of one of the two, `jan-2` may be jan on a new computer, and jan's old key may be stolen. So jan is on hold until I say which it is (`Person.Same`, `samePerson`). On a yes the new key takes the place of the old one, and the name, rule and groups stay. Other open questions stay open: if someone else came between the two, the question is then whether they are the one with the new key. herdctrl never says yes by itself, because everyone can call themselves jan, and a notice from an old key can name any new one.

### With GitHub

herdctrl's line is the directory of keys. **Continue with GitHub** opens `/connect` on the site with the port of the app and a random state. The site asks GitHub who it is, and sends the browser back to `/signed` on 127.0.0.1 with a code that works once. The app trades it for a session, and proves its key. No `gh` is needed, and nothing is put on GitHub.

The line says which key is whose to the people of the projects they linked (`Me` and `People` of `online`), and for one key at a time to whoever holds it already (`/line/who`). `confirm` asks the line first. An older herdctrl made a public gist whose description is `herdctrl key <SHA-256 of the public key>`, and people who still have one are found there next. `leaveGitHub` deletes mine once the line knows me, everyone I work with, and everyone with an open invitation of mine. Nothing makes a new one. With `HERDCTRL_CLOUD` empty there is no line: then `gh` says who I am, others can't check it, and people connect with a link.

So the cloud could name a false key. That alone connects nobody: the key must also come in an invitation or an answer on the project's own remote, where only people who can push may write.

**Invite** takes a GitHub name, and makes an invitation in each project of that owner that both can push to. Its ref also holds an ordinary link for that one project, and a hash of the name. Their watcher shows it when they are signed in with that name, and only when the line or the gists of the account named in the link say that the link's key is theirs.

Everyone who can read the project can read this link, and everyone who can push can answer it or write one. So the ref proves nothing. An answer to an invitation for an account counts only when the line or that account's gists say that the key in the answer is theirs. Any other answer is deleted, and the invitation stays open. An invitation without a confirmed account is not shown.

A new key of an account I already work with means that they started anew (see "Several computers"). Once we connect again it replaces the old key, and keeps the person's rule, places and what they used. Until then neither key gets anything: when the line names another key for someone's account, `holdPeople` stops the one I know, on the line and in git, and no result of theirs goes into my files. They may have made one before they changed computers, and once we connect again nothing opens it. So until then I can look at it, with a warning (`doubt` in `back.go`), and put it on a branch. It never comes in by itself (`letsIn`). That only stops a key and takes none, so a line that lies can stop tasks and cannot read one. Who is not on the line hears it from the old key itself (see "Several computers"). A link does not prove that its maker holds the key, and whoever has the old computer does hold it. So a key that is known to be replaced connects nobody (`over` in `invite.go`), not even someone I have yet to meet: one that is older than the newest one of its account, one that is on hold, and one that a person of mine had before (`Person.Before`). It counts again only when its own account is confirmed with it, or after I removed the person. The account counts by its number and not by its name, because a name can change hands.

`gh` does the asking, so herdctrl sees no login.

The field for a name searches while the person types. The page itself filters who can push to my projects. After a short pause, `findPeople` asks GitHub for the exact login, my organizations' members with the people I follow (kept for 10 minutes), and its search over everyone. So GitHub sees what is typed there. Finding someone gives them nothing: an invitation still needs their push access.

This trusts GitHub, and whoever controls the person's GitHub account. Both already decide who can push to the project.

The link only says who to trust; the random bytes say who may answer.

## Watching without hooks

Hooks would change each person's setup and do not run in folders they have not trusted. The agents already write their sessions to files, so herdctrl reads the files of the projects that were added.

- Claude has stopped when an entry says `rate_limit_info.status` is `rejected` and no real answer follows. Real entries look like `cmd/herdctrl/testdata/claude-limit.jsonl`.
- Codex writes a reading of its limits (`rate_limits`) after each answer. A reading at 100% is not a stop: real sessions show the five-hour window at 100% while every turn still got its answer, because credits paid for it (`cmd/herdctrl/testdata/codex-credits.jsonl`). Codex has stopped when an `error` event says `usage_limit_exceeded`, when a reading names `rate_limit_reached_type`, or when a turn ends without an answer while the last reading was full. No real Codex stop has been seen yet, so the first two come from the names in the Codex program.
- Antigravity writes each conversation to `~/.gemini/antigravity-cli/brain/<id>/.system_generated/logs/transcript.jsonl`. [Its docs](https://antigravity.google/docs/hooks) give that place to hooks. The shape of the lines, as in `cmd/herdctrl/testdata/gravity-limit.jsonl`, is from version 1.6.4 with a pretend server behind it. The folder of a conversation is only in `cache/last_conversations.json`, which holds the last one of each folder, so herdctrl reads only that one. A session has stopped when its last entry is an error 429 and `agy usage --json` says that the week or the five hours are used up. The reset also comes from there, because the transcript has none, and a 429 alone can mean that Google is busy. Once the limit has reset, the stop is gone and herdctrl does not open that session again by itself. No real stop on a plan has been seen yet.
- Muse writes `~/.local/share/muse/sessions/<year>/<month>/<day>/<id>/session.jsonl`, and what its subagents do in folders below that. It has stopped when a turn ends with `terminal` `failed` and a reason that says `Subscription quota exhausted` and when it resets. The shape of the file, as in `cmd/herdctrl/testdata/muse-limit.jsonl`, is from Muse Code 1.5.5 with a pretend server behind it. No real stop on a plan has been seen yet. A plain 429 is no stop, because Muse tries that again by itself.

## Which projects

`suggest` reads the folders of recent agent sessions and lists one checkout for each project, a normal checkout before a worktree. `Settings.Follow` holds the owners, or `*` for everything, whose projects are added as they appear, looked for every 10 minutes. A project taken out by hand goes in `Settings.Skipped` and is not added again.

With more than 12 projects, a project where I work with nobody is asked every 10 minutes and not at each look, and at most 12 remotes are asked at once.

## My next agent

A person comes first, so this is off until I switch on `Settings.OwnFirst`. Then, when a session of mine stops, `nextAgent` takes the first agent in `Settings.Order`, other than the one that stopped, whose last reading has room in the week and in the five hours and that has no session of its own waiting for a reset. The watcher writes a handoff with `By` set and state `next`, and the app opens `herdctrl continue <id>` in a terminal, the same way it does after a teammate's result. That starts the agent in the checkout with the message from `render` as its first prompt, and marks the handoff `going`. The handoff's ID is a hash of the session and the time of the stop, so one stop makes one handoff, and a handoff that exists is never opened again by itself. A stop that does not go on by itself, because it is old or not the newest, stays, and the view offers the agent. The teammate rules apply when no agent of mine can go on. With the cloud, the line then says in which order to ask the people they allow (`advised`). Without its answer, it is the order of my list. With `WhenReset` "continue", the newest stopped session of a checkout goes on in itself up to 12 hours after its reset, when nobody else had that stop. A task that a teammate has not taken by then is withdrawn first.

Antigravity runs as `agy --prompt-interactive <message>`, with the person's own settings, like `claude <message>` and `codex <message>`.

Muse runs as `muse --contributor-mode off <message>`. A Muse that does not know the flag refuses to start, so no code goes out under the wrong setting. `muse resume` takes no message, so a Muse session goes on in a new one, which gets the message and what the old session was about.

`muse usage --json` gives no numbers while no five-hour window is open. `Usage.Quiet` says so. Such a Muse may be the next agent, unless its last reading was a full week that is not over.

`Settings.Met` lists the agents that herdctrl knew when the order was chosen. One that it learned since joins at the end, once.

A session goes on with `claude --resume` or `codex resume` and the result's note as its next message. If the Claude session is still open in a window, herdctrl forks it, because two windows must not write one session.

A session that I passed on early can still reach its limit. While a teammate has the checkout's task, no agent of mine goes on there by itself.

## Autopilot

Three settings of the sender make a task go and come back without a yes: `WhenOut` "send", `WhenBack` "put" and `WhenReset` "continue". On the other side, `Rule.Offer` "start" lets the tasks of one person start. Nothing else does, and a sender cannot see or change it. `WhenLimit` says which limit sends a task: "week", or "any" for the five hours too, when that reset is more than an hour away (`Settings.sends`). Once the limit has reset, no other teammate is asked.

- **Start.** After each look, `server.drive` in `auto.go` starts the oldest task that may start, as `herdctrl take <id> --auto` in the background. One runs at a time on a computer. It needs a reading of the usage and a version of the agent that the limits were tried on (`oldest` in `agent.go`). Otherwise the task waits as a new one and says why. A run ends when its standard input does, so it never outlives the watcher, and the next watcher goes on in the same copy. It also ends after 3 hours, at the share, when the sender takes the task back, when their rule is no longer "start", and with **Stop and give back**. A box that a look finds missing is over for good (`forget`), so an old copy of it starts nothing. Someone who can push could put it back before that look. Then the task goes on or runs again within the share, and the sender ignores the result. After three failures the task goes back, and so does one from a person I now say never to.
- **The agent** runs as `claude --print` or `codex exec` with the same closed sandbox as rule 5, in its own process group and without a terminal. What it leaves running in that group ends with it. A program that left the group, or any on Windows, can stay, inside the sandbox. Claude has `--permission-mode dontAsk` and Codex `approval_policy="never"`, so nothing waits for a person: what the sandbox does not allow fails. There is no way for the sender to allow more: a reply is a text file for the agent.
- **Questions.** The agent writes `.herdctrl/question.md` and ends. herdctrl seals the text for the sender, without secrets, and starts nothing until the reply is there. The reply names the exact question by its digest. It is written with `os.OpenRoot`, because the agent could have made its notes folder a link, and only regular files are read, because it could have made a note a pipe.
- **Results** go in through the same `bring` as by hand. So a file that changed, or one that runs programs by itself, still means a branch, and after a branch no session goes on by itself. One that changes `.gitignore` or an agent's instructions (`steers` in `back.go`) waits for the sender to look. So does one that comes when its task is over already, or from someone who is on hold or does not work with the sender in the project (`letsIn`). Everything else goes in unread, and the sender's own agent may then run it, for example as a test. The sender confirms that when they switch it on.
- **Awake.** While a task runs, the computer does not go to sleep for being idle. With `Settings.Awake` that also holds while it waits, on mains power only. It uses `caffeinate`, `systemd-inhibit` or `SetThreadExecutionState`. None of them keeps a laptop awake with its lid closed.

A permission question of the sender's own agent is not herdctrl's, and still waits for them.

## The skill

`skill/SKILL.md` tells Claude Code and Codex which command fits which request. herdctrl writes it to their folders for skills only when I switch it on, with its own path inside. Every rule is in the commands, so the skill can grant nothing: `--once` skips only the sender's places, and `parcels` still ignores the task when the receiver's places do not cover the project. A teammate's task cannot use it, because the sandbox closes `~/.herdctrl` and has no network.

`herdctrl tasks` asks the running watcher and does not look by itself, because a second watcher could pass on the same task.

## The share you lend

What a task may use is the smallest of these: the person's share minus what they used, what you lend of that agent (`Settings.Lend`) minus what everyone used of it, and what you have left. Shares are per agent. The task runs on the first agent in `Settings.Order` where that is above zero. Antigravity and Muse are never among them, whatever the settings say (see "Two agents that are locked"). Three failed readings in a row stop the task.

A task names the Claude family it began with. The taker's herdctrl passes that family to `--model` when `Settings.Never` allows it, and otherwise the first allowed of Opus, Sonnet, Haiku and Fable. With all of them blocked, Claude lends nothing.

Plans do not publish their limits as tokens, so herdctrl counts only in percent of a week. Percentages of different plans cannot be added up, so there is no "tokens in the pool" number.

## Two agents that are locked

A teammate's task never runs on Antigravity or Muse today, because the terms of Google and Meta forbid it. The path is built. `lends` in the `agents` table (`agent.go`) is false for both, and it is the only lock. It is compiled in, and no setting, variable, file or answer of the site changes it. The tests open it from `TestMain`. An unlocked agent lends 0% until its owner says otherwise.

What follows was tried on 27 December 2026 on Linux with `agy` 1.6.4 and `muse` 1.5.5, a made-up key and a pretend server. No account was used. The code is in `lent.go`.

**Antigravity** runs with `--no-server --sandbox --settings <json>`, and alone also with `--output-format stream-json --print` ([flags](https://antigravity.google/docs/cli/reference), [headless](https://antigravity.google/docs/cli/headless)).

- Its sandbox held. A command saw the copy and the tools, not the rest of the home folder, and had no network. Without the kernel's namespaces a command was refused and did not run open. A command that asks to leave the sandbox needs a yes, and alone that ends the run.
- `--settings` takes the place of the person's own rules, also of `command(*)`.
- Its file tools are not in the sandbox. Rules hold them to the copy, and keep them out of `.git`.
- It runs hooks and MCP servers outside the sandbox, and alone it does not ask first. A command could write `.agents/hooks.json` for the next start. So herdctrl refuses a project that has such files, makes the five folders where they could be, closes them for writing, and refuses while the person's own hooks or servers are on.
- The sandbox on a Mac was not tried. So it starts by itself only on Linux (`alone` in the table).

**Muse** runs with `--contributor-mode off --approval-mode untrusted --approval-judge off --sandbox-network restricted`, and without web search ([permissions](https://dev.meta.ai/docs/muse-code/permissions)).

- Its sandbox is too weak to be alone with a stranger's code. It "keeps the rest of the filesystem read-only", which is not closed: a command read a planted key in `~/.ssh` and listed the home folder. Its own `read_file` tool also read files of the home folder without asking.
- So it never starts by itself. With a person there, each command waits for their yes, and the sandbox still stops writes outside the copy and the network. That person can miss a command that reads too much, and a file that `read_file` opens is not asked about.
- A profile that denies single folders worked on Linux, but its docs do not describe it, so herdctrl does not use it.
- It asks to trust the folder and then runs the project's hooks and servers outside its sandbox. herdctrl refuses the same things as above. It does not look into Muse's plugins, which can bring hooks too.

On Windows neither runs a teammate's task. Both use the lender's usual model. The commands get none of the lender's variables that begin with `AGY_`, `ANTIGRAVITY_` or `MUSE_`, because one could open the sandbox.

## The app

`herdctrl app` serves one page on `127.0.0.1`, on a random port, with a random key that every request for data must carry. `app/herdctrl.swift` puts that page in a window and adds the menu, the notifications and Open at Login. When the app quits, the watcher stops within about five seconds.

The watcher looks every minute, every 5 seconds in the half hour after an invitation, and after each action in the app. It asks up to 12 remotes and every agent at the same time. A remote that gives no answer in 20 seconds, such as one behind a VPN that is off, is asked again five minutes later without a look waiting for it, and its project shows the problem until then. So one remote out of reach slows one look, not each look and each action.

On Linux and Windows there is no app around it. `herdctrl app` opens the page in the browser and shows each alert once through `notify-send` or a Windows toast, and the install scripts start it at login. On Windows, `~/.herdctrl` gets an access list for the person and the system only, because file modes mean nothing there.

## New versions

`update.go` gets them from the site that the download came from (`cloudAddress`). `scripts/site.sh` puts the public half of a key into the downloads (`updateKey`), and the other half stays on the computer of whoever brings out versions. So whoever breaks into the site can keep new versions away, and cannot send one.

- **What is signed** is a list: a title, the version, the address of the site, and the SHA-256 of each file. A list with an older version or for another site is refused, also when it is signed.
- **The new one runs before it replaces anything.** It is unpacked beside the old one, and `herdctrl version` there has to answer with the version of the list.
- **They change places in one step.** On a Mac that is `renamex_np` with `RENAME_SWAP`, on Linux a rename. Windows cannot replace a program that runs, so the old one moves aside, and the next start deletes it.
- **Then the old one ends.** It lets go of its lock and starts the new one. Inside the Mac app it ends with code 75, and the app starts again.
- **Nobody is interrupted.** It waits for the action that runs, for a teammate's task on Autopilot, and until no page was looked at for ten minutes. A task in a terminal goes on with the program that it began with.

## The cloud

A machine in the cloud can stand in for this computer while it is off. `cloudAddress` in `cloud.go` is where people get one. It is empty in this repository, so an app built from it does not mention a cloud and talks to none. The downloads of a site have its address (`scripts/site.sh`).

With an address, Settings asks for the code that the cloud's site shows. After each look, `syncCloud` sends what makes me myself to my teammates (`cloudFiles`), when it changed. It is sealed with ML-KEM-768 and X25519 for a key that was made on the machine. The cloud's keeper signs that key and whose machine it is on GitHub. herdctrl has the public half (`cloudSigner`), and compares the account with mine, as `gh` knows it, or with the first machine. So whoever breaks into the site cannot have my key sent to a machine of their own. Without `gh`, that first link trusts the site to name the right account.

Whoever controls the keeper too could sign a machine of their own. So `cloud.json` keeps the key of the first machine, also when the link is lost, and another one gets nothing until its person chose "Link it" in Settings. The first link is trusted.

The site learns only which GitHub projects I have and what the line tells it. Someone who linked no plan there has no machine, and then nothing secret leaves this computer. When someone signs in to their first plan there, the line says so, and everything goes there. Unlinking deletes it there, and so does `herdctrl uninstall`.

**What ran on the machine** (`machine.go`) comes from Boat, whose computer it is. The site gives a key for the list of only that machine, once, and herdctrl then asks Boat itself every eight hours, because Boat forgets after a day. So the site cannot hide a line, and the list goes on for a month when the link is lost. Settings show it, with a warning for what is not from herdctrl, for a time when nobody looked, and for a list that cannot be read. All words are in `internal/watch/watch.go`. The cloud has the same file, and a test there fails when they differ, so change both.

**The line** (`line.go`) carries boxes through the cloud. A new task takes it when the line lists its person for that project, and goes through git otherwise, also when the line gives no answer before the task is sent. When the answer to a change is lost, the list says whether it arrived. If the list does not come either, herdctrl says that it cannot tell, and `Handoff.Line` keeps the task away from git until it can. The cloud learns who sends a task to whom, when, in which project and how large it is. It can open nothing, and herdctrl trusts it no more than a remote that anyone can push to: the same headers, sizes and rules hold.

- **My key is proved, not sent.** The line asks for a proof with the key itself, made for its own address. No request follows a redirect, because the session would go along.
- **News comes at once.** One question stays open while the app runs, and a look starts when it is answered. That look asks the git remotes too, so it takes as long as the slowest one.
- **One computer of mine works on a task.** The claim names the computer inside the seal, and that decides who has it, not what the line says (`others`). The one that claimed it holds it. When another goes on, the first one's next save says so (`errHeld`), its agent stops and nothing more is sent. The cloud alone decides when its machine goes on for me: it leaves a note in `taken` there that names no claim.
- **Settings show what the line says.** Its list also has the plans that I linked and who may use them, so a change there is news like a task. `cloud.json` keeps the last answer.
- **A machine changes nothing but tasks on the line.** With `Machine` in `cloud.json`, herdctrl never links, unlinks or sends its identity, and leaves the tasks in git alone.

**Several computers** (`computers.go`, `shared.go`). One person has one key, and each of their computers holds it. So nothing changes for teammates, and a box opens on all of them. The formats are in `docs/COMPUTERS.md` of the cloud.

- **Joining needs the person at both computers.** The new one makes a key pair for this question and shows a code. The other one seals my key, people and rules for that pair, and only after the code proves which pair is the right one. Otherwise the cloud could put a key of its own in between. The answer proves the code too, so the cloud cannot hand out an identity of its own. A code has 12 letters, takes long to check on purpose, and is good for one question and 10 minutes. A new one comes only when the person asks for it.
- **A join ends whole or not at all.** `join.json` says who this computer is about to be. The steps in `becoming` can each run twice, the key goes almost last, and `load` finishes what something interrupted. What was here before is in `before-<date>`.
- **The shared note** has my name, people, groups, rules and what each computer lent. It is sealed with my key, and the cloud keeps it without reading it. `merge` takes what changed on each side since the last note that both knew. When both changed the same thing, the stricter one wins, so a rule that one computer tightened is never loosened by the other. Someone I removed stays out for 30 days, also when an old invitation of theirs is answered. A note is written down before it goes, and without an answer the very same one goes again, so the cloud never has two for one version to choose from. `Taken` also says when each computer last wrote, which every version passes on. By that a computer sees that its own note arrived after all, and what it took back since stays out (`arrived` in `shared.go`). An older or changed note is refused, also when the cloud says after a new link that it has none any more, because the count goes on above all that were there (`noteAhead`). One from a newer version of herdctrl changes nothing here until this one is updated. `Format` is the oldest one that has everything in the note: 2 when a person has `Before` or `Same`, which versions up to 1.7.1 would drop, and 1 otherwise, so that those go on until then.
- **A task goes to whichever computer can do it.** One that cannot leaves it to another one that can for 10 minutes, and declines only then. What I lend counts over all of my computers, for each account. They compare accounts by a keyed digest, so nobody else learns that two people share one. Codex does not say which account it is, so what another computer lent of Codex counts for all of them.
- **Signing out** ends this computer only. So does **removing** another one, which keeps its copy of my key. A new key at each removal would put all my computers out and make everyone connect again, so the app says what stays and offers to start anew instead. **Starting anew** is for a computer that is lost or stolen: it makes a new key, always, and puts the other computers out. Their tasks and people then stand on an old key, so everyone connects again.
- **People who are not on the line** hear in git that a key is over (`over.go`). Before the old key goes, it seals a notice for each person, and `refs/herdctrl/over-<digest of the old key>` keeps them in each project that we share. Whoever finds one holds the old key, in each look and before a task is taken or sent by hand. Only someone with the old key and the secret between the two can make a notice, so a teammate or a stranger cannot stop anyone else. A thief can, and gains nothing: a notice stops a key and brings in none. They can also delete it while their git login works, so `tellOver` puts it back in each look until we connected again. `herdctrl uninstall` leaves it there. For a week, each look also takes invitations with the old key off the remote (`endInvitations`), or an old link would connect someone to the thief. A key that was stopped by mistake counts again after the other person removed me and connected once more. Versions before this one leave the ref alone and hear nothing.
- **A cloud machine** takes the new key only once the person chose Link again on the site.

**What goes wrong** (`trouble.go`) reaches the site only as one word of `internal/check/faults.go`, and only after a yes in Settings (`tellUsual` is what holds before that). An error gets its word where it is made (`as`), and `notes` counts it once an hour for each word in `trouble.json`. An error without a word is not counted, so a new one says nothing by accident. `tell` sends the counts after a look, with the version and the system, when nothing else waits for it. Whatever the site answers, they are gone then, so a site that is old or refuses them is not asked twice. The site has the same list, and a test there fails when they differ, so change both.

## Left out on purpose

**Starting teammates' tasks unless someone chose it.** It is off for each person, and switching it on names the risk. This is why. Read on 2026-12-19 and 2026-12-22, and not legal advice:

- Anthropic's [usage policy](https://www.anthropic.com/legal/aup) bans "services that route requests through consumer subscriptions".
- Its [consumer terms](https://www.anthropic.com/legal/consumer-terms) restrict automated access without an API key.
- Its [Team plan page](https://support.claude.com/en/articles/9266767-what-is-the-team-plan) says "Usage limits can't be transferred or shared between team members."
- OpenAI's [terms](https://openai.com/policies/terms-of-use/) ban "circumventing any rate limits or restrictions".

- Anthropic's [legal page for Claude Code](https://code.claude.com/docs/en/legal-and-compliance) says that limits "assume ordinary, individual usage of Claude Code and the Agent SDK".

No page rules on this exact design. A person who decides to do a task with their own agent on their own login is the careful reading. A computer that does it with nobody there is further from it. Ask Anthropic and OpenAI in writing before a company relies on it. The sandbox is the other limit. A container would be a stronger wall, because Claude Code's sandbox ["isn't a security boundary"](https://code.claude.com/docs/en/sandboxing).

**The company pool.** It needs each person to publish what they offer. If it is built, show offers and never idle time, because [idle time is workplace monitoring](https://www.algoodbody.com/insights-publications/article-29-working-party-opinion-on-data-processing-at-work).
