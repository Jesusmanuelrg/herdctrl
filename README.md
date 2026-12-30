<p align="center">
  <img src="docs/art/banner.png" width="420" alt="herdctrl — three sheep on green hills">
</p>

<h1 align="center">Hand off coding tasks without starting over</h1>

<p align="center">
  <strong><a href="https://herdctrl.com/get">Download</a></strong> ·
  <a href="#quickstart">Quickstart</a> ·
  <a href="#how-to-use-it">Usage</a> ·
  <a href="#security">Security</a> ·
  <a href="#build-from-source">Build</a>
</p>

**When Claude Code or Codex hits its limit, switch agents locally or pass the task to a teammate.**

herdctrl sends what a Git branch leaves out: your request, what the agent tried, and your uncommitted changes. You get a diff back without waiting for a reset or explaining the task again.

## Quickstart

[Download herdctrl](https://herdctrl.com/get) for macOS, Windows, or Linux. Both of you need Git, push access to the same repo, and a signed-in Claude Code or Codex CLI.

Select the repo and invite a teammate under **People → Invite → A friend**. Once they accept, run these commands from your respective checkouts. On macOS, [enable the CLI first](docs/INSTALL.md#5-send-a-first-task).

| Who | Command | Action |
| --- | --- | --- |
| You | `herdctrl pass ben` | Send task |
| Ben | `herdctrl take` | Run agent |
| You | `herdctrl back` | Review diff |

`pass` uses your latest session. Replace `ben` with the name under **People**.

**Solo?** Enable **Settings → Use my own other plans first** to continue in the same checkout with your next available agent.

## How to use it

### Connect once

1. **Add the repo.** Choose **Continue with GitHub** or **Not now** for Git only. Confirm your plans and select the repo under **Your projects**.
2. **Invite by GitHub name** (`gh auth login` first) or choose **Make a link instead**. Ben pastes the private link under **People → Invite → A friend**. Compare codes if prompted.
3. **Set limits.** Under **People**, select Ben to choose when you'll help and how much of your week his tasks can use.

<p align="center">
  <img src="docs/art/people.png" width="380" alt="People: invite a teammate, group collaborators, and set limits for each person">
  <img src="docs/art/now.png" width="380" alt="Now: Claude has hit its limit on the export button task. Wait or pass it on.">
</p>

### Hand off a task

Claude built the **Export** button but hit its limit before writing the CSV. Choose **Now → Pass it on**, or use the CLI at any time:

```sh
herdctrl pass ben --note "Write the CSV and test fields with commas."
```

1. **Send.** Check the messages and files. Select **Send to ben**. In the CLI, type `d` for the diff, then `y` to send.
2. **Finish.** Ben chooses **Help → Take it**. His agent works in a separate checkout. Ben reviews the changes and sends them back.
3. **Apply.** Choose **See changes → Put it in my files**. Nothing is committed. Conflicts go to `herdctrl-result/<id>`.

<p align="center">
  <img src="docs/art/pass.png" width="380" alt="Send to Ben: export.go and its test go with the task. The .env file stays behind.">
  <img src="docs/art/back.png" width="380" alt="Ben's result: review the CSV writer and test before applying the diff">
</p>

Claude Code and Codex can send and finish tasks. Antigravity and Muse Code are send-only for teammate handoffs.

## Security

- **You hand off work, not usage limits.** Everyone uses their own account. [Provider terms](docs/DESIGN.md#left-out-on-purpose)
- **Tasks are encrypted locally.** They travel via temporary Git refs (`refs/herdctrl/`) or the downloaded app's [relay](docs/DESIGN.md#the-cloud).
- **Review untracked files.** [Secret filters](docs/GUIDE.md#what-is-sent) can miss things. The sender receives encrypted progress saves before final review.
- **Only invite people you trust.** Commands run in the agent's sandbox without network access. [Autopilot](docs/GUIDE.md#autopilot) skips manual review and is off by default.

## Build from source

Requires [Go 1.21+](https://go.dev/dl/). On macOS 13+, run `xcode-select --install` first.

```sh
git clone https://github.com/Jesusmanuelrg/herdctrl.git
cd herdctrl
./install.sh
```

On Windows, replace the last line with `powershell -ExecutionPolicy Bypass -File install.ps1`. On Linux, Claude Code needs `bubblewrap` and `socat` to run a teammate's task.

To try a handoff **without installing**, run `go test -v -run '^TestRoundTrip$' ./cmd/herdctrl` after cloning on macOS or Linux. It uses temporary checkouts and stand-in agents.

## Get involved

If herdctrl saved you time, [star the repo](https://github.com/Jesusmanuelrg/herdctrl) so other developers can find it.

Want to [contribute](CONTRIBUTING.md)? [Open an issue](https://github.com/Jesusmanuelrg/herdctrl/issues/new/choose) and wait for a maintainer to assign it to you before sending a pull request.

[Install and troubleshoot](docs/INSTALL.md) · [User guide](docs/GUIDE.md) · [Design](docs/DESIGN.md) · [MIT license](LICENSE) · [Third-party notices](THIRD_PARTY_LICENSES)

Made by [Jan Carbonell](https://x.com/ironcarbs) and [Jesus Remon](https://x.com/TheCreatorAbove).

<p align="center"><sub>Mind the wolf.</sub></p>
