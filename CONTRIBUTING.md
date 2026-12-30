# Contributing to herdctrl

Thank you for helping. We talk first and code second, so nobody spends a weekend on something we can't merge.

**Issue → a maintainer assigns it to you → pull request.**

## 1. Open an issue

Look [whether it is there already](https://github.com/Jesusmanuelrg/herdctrl/issues?q=is%3Aissue). If not, [open one](https://github.com/Jesusmanuelrg/herdctrl/issues/new/choose) and explain it so that someone who has never seen the problem understands it:

- **A bug:** what you did, what you expected, what happened, and your version (`herdctrl version`).
- **An idea:** the problem first, then what you would change.

One thing for each issue. If you want to do it yourself, say so in a comment under it.

## 2. Wait until it is assigned to you

A maintainer reads it and answers with one of these:

- **Yes:** we assign the issue to you. That is your go.
- **Not yet:** we ask a question, or suggest another way.
- **No:** we say why, and close it.

Someone else's issue works the same way: comment that you want it, and wait until it is assigned to you. If you can't go on, just say so. After two weeks without news we may give it to someone else.

## 3. Open a pull request

- Write `Fixes #123` in it, with the number of your issue.
- Do what the issue says and nothing else. Something new you found on the way is a new issue.
- Add a test that fails without your change.
- Run `scripts/check.sh`. It needs Go and [govulncheck](https://go.dev/doc/tutorial/govulncheck).
- For something people see, add a picture from before and after.

You can use a coding agent, of course. But read every line first: you answer for it, and you explain it when we ask.

We close pull requests without an assigned issue, whoever they are from. It isn't personal, and we can open them again once the issue is assigned. **Typos and broken links are the exception:** just send those.

## Security

Never open an issue for a security hole. [Report it privately](https://github.com/Jesusmanuelrg/herdctrl/security/advisories/new).

## Where things are

| | |
|---|---|
| `cmd/herdctrl` | The program |
| `internal` | What it shares with herdctrl's site, and its post-quantum seal |
| `app` | The page, and the Mac app around it |
| `packaging` | The Linux and Windows installers |
| [docs/DESIGN.md](docs/DESIGN.md) | How it works and why. Read it before a larger change |

What you send is under the [MIT licence](LICENSE), like the rest.
