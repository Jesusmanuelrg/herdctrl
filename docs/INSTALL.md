# Install herdctrl

**The short way:** [download herdctrl](https://herdctrl.com/get), open it, and go on at [step 3](#3-set-it-up). It keeps itself up to date.

This guide also shows how to build it from this repository. When you sign in with GitHub, tasks go over our line, sealed so that we cannot open them. If you do not sign in, they go through the git remote your projects already use, and there is no server and no account with us.

It takes about five minutes. Each person who works with you does the same on their computer.

1. [Check what you need](#1-check-what-you-need)
2. [Install](#2-install)
3. [Set it up](#3-set-it-up)
4. [Connect a teammate](#4-connect-a-teammate)
5. [Send a first task](#5-send-a-first-task)

Later: [update](#update), [remove](#remove), [install it for a team](#install-it-for-a-team), [when something does not work](#when-something-does-not-work).

## 1. Check what you need

| | |
|---|---|
| **An agent** | Claude Code or Codex, installed, with you signed in |
| **git** | With push access to the projects you share |
| **[Go](https://go.dev/dl/) 1.21 or later** | It builds herdctrl. It downloads the exact version it needs by itself |
| **[GitHub's `gh`](https://cli.github.com)** | To connect with people by their GitHub name. Run `gh auth login` once. Without it, you connect with a link |
| **On a Mac** | macOS 13 or later, and Apple's command line tools: `xcode-select --install` |
| **On Linux** | For Claude to run teammates' tasks: `bubblewrap` and `socat`. For notifications: `notify-send` |

## 2. Install

First get the code:

```sh
git clone https://github.com/Jesusmanuelrg/herdctrl.git
cd herdctrl
```

Then run one command in that folder.

### Mac

```sh
./install.sh
```

herdctrl is now in Applications and in your menu bar. It opens by itself when you log in, so that it keeps watching. **Open at Login** in its menu switches that off.

### Linux

```sh
./install.sh
```

It needs no root. herdctrl opens in your browser, is in your applications menu, and starts when you log in.

### Windows

```
powershell -ExecutionPolicy Bypass -File install.ps1
```

It needs no administrator. herdctrl opens in your browser, is in the Start menu, and starts when you log in.

Nobody has tried this on a real Windows PC yet. Please open an issue if it fails.

## 3. Set it up

herdctrl asks three things the first time:

1. **Continue with GitHub.** Your browser opens herdctrl's site, which asks GitHub who you are. So teammates know that a task is really from you. Nothing is put on your GitHub account.
2. **Your plans, then your projects.** herdctrl shows the Claude and Codex accounts on this computer, and asks who pays when it can't tell. It found the projects in your recent agent sessions. This shares nothing.
3. **Invite someone**, or do it later.

## 4. Connect a teammate

They need herdctrl installed and push access to the same project.

- **By GitHub name:** open **People**, press **Invite**, then **A friend**, and choose them. Their herdctrl shows the invitation, and they press **Accept**.
- **By link**, for a project that is not on GitHub, or for someone without GitHub: open **People**, **Invite**, **A friend**, **Make a link instead**, and send it over a chat where you know it is them. They paste it in the same place. It works once, for 7 days.

You are connected when both of you see the other under **People**. It can take a few minutes.

## 5. Send a first task

Try it once before you need it:

1. In a project you share, start Claude Code or Codex, ask for something small, and close it.
2. In that folder, run `herdctrl pass <their name>`. You see everything that goes before it goes.
3. Your teammate gets a notification, looks at the task and takes it. Their agent works on it in a separate copy.
4. When it is back, herdctrl tells you. Look at the result and put it in your files.

On a Mac, run this once, so that the command `herdctrl` works in a terminal:

```sh
sudo mkdir -p /usr/local/bin && sudo ln -sf /Applications/herdctrl.app/Contents/Helpers/herdctrl /usr/local/bin/herdctrl
```

If the app is in your own `Applications` folder, add this line to `~/.zshrc` instead. It needs no administrator:

```sh
alias herdctrl="$HOME/Applications/herdctrl.app/Contents/Helpers/herdctrl"
```

That's all. From now on herdctrl notices by itself when your agent runs out. The [guide](GUIDE.md) has every setting.

## Update

**A herdctrl from its site keeps itself up to date**, on a Mac, Windows and Linux. It asks the site every four hours, and takes only a version that herdctrl's own key signed. The new one goes in when no task runs and nobody has looked at herdctrl for ten minutes. Until then **Now** shows it with **Update now**. Your people, settings and tasks stay. Switch it off under **Settings**, **Keep herdctrl up to date**, and it waits for you.

It cannot replace itself where you may not write, such as in `/usr/bin`. **Now** then says so, and you install the new one yourself. That leaves one herdctrl, because it takes the place of the old one.

**A herdctrl that you built never updates itself and never calls home.** In the folder you cloned:

```sh
git pull
./install.sh
```

On Windows, run `git pull` and the `install.ps1` line again. Your people, settings and tasks stay.

To hear about new versions, press **Watch**, **Custom**, **Releases** on the GitHub page. `herdctrl version` says which one you have. Update together with your teammates: the release notes say when two versions cannot open each other's tasks.

To go back to an older version, run `git checkout v1.2.0` and install again. `git checkout main` returns to the newest.

## Remove

| | |
|---|---|
| **Mac** | Click the sheep in the menu bar and choose **Remove herdctrl…** |
| **Linux** | `~/.local/share/herdctrl/uninstall.sh` |
| **Debian or Ubuntu, from the `.deb`** | `pkill -f 'herdctrl app'; herdctrl uninstall && sudo apt purge herdctrl` |
| **Windows** | `powershell -ExecutionPolicy Bypass -File "$env:LOCALAPPDATA\Programs\herdctrl\uninstall.ps1"` |

Do not only drag the Mac app to the Trash. macOS tells an app nothing about that, so your key and settings would stay. If you did, install herdctrl again and remove it from its menu. An older herdctrl put your key in a public gist. If you removed that one by hand, delete the gist that starts with `herdctrl key` at [gist.github.com](https://gist.github.com).

Each of these asks first, and then deletes:

- your herdctrl key on GitHub
- your invitations and tasks on your projects' remotes. A teammate who waits for you hears that you can't take their task
- the herdctrl skill of your agents
- the folder `.herdctrl` in your home folder, with your key, people, settings and the copies of tasks you took

It tells you what it could not reach, such as GitHub without a network. To keep the folder `.herdctrl` for later, tick **Keep** on the Mac, or add `--keep` to the command. Without the key you have to connect with everyone again.

If you added the command on a Mac, also run `sudo rm /usr/local/bin/herdctrl`.

## Install it for a team

You can fork this repository, and everyone clones your fork. Then you decide which version your team gets, and when.

Or build installers once and hand them out, so that nobody else needs Go:

| | Command | You get, in `dist/` |
|---|---|---|
| **Mac** | `app/build.sh`, on a Mac | A `.dmg` for Apple and Intel chips |
| **Linux and Windows** | `scripts/package.sh $(cat app/VERSION)`, on a Mac or on Linux with `zip` | `.deb`, `.tar.gz` and `.zip` files, and their checksums |

- **Mac:** other people's Macs block an app without a Developer ID. With an Apple Developer account, sign it and have Apple approve it:

  ```sh
  HERDCTRL_SIGN="Developer ID Application: ..." HERDCTRL_NOTARY_KEY=AuthKey_<id>.p8 HERDCTRL_NOTARY_ISSUER=<issuer id> app/build.sh
  ```

- **Debian or Ubuntu:** `sudo apt install ./herdctrl_<version>_amd64.deb`, or `_arm64`. The watcher starts at the next login.
- **Other Linux:** unpack the `.tar.gz` and run the `install.sh` inside it.
- **Windows:** unzip it, and run the `install.ps1` inside it with the same line as above. It is not signed, so SmartScreen or an antivirus may warn.

Before you start, check with whoever runs your git host:

- It must accept pushes to `refs/herdctrl/*`, with unsigned commits by `herdctrl@localhost`. GitHub does. Its rules for branch names, signed commits and emails cover branches and tags, so they do not stop them. Its push rules, which limit file paths, types and sizes, do count. We have not tried GitLab, Bitbucket or a server of your own.
- Read [For a company](GUIDE.md#for-a-company) about your agent's plan.

## When something does not work

| You see | Do this |
|---|---|
| "Go is missing", but you installed it | Open a new terminal |
| "GitHub's gh is not signed in" | Run `gh auth login`, then try again. Or invite them with a link, which needs no `gh` |
| Your invitation could not go to the project | You need push access. Check that `git push` works there |
| "GitHub does not confirm it" | They sign out under **Settings** and in again, or you use a link |
| A project shows a problem | herdctrl cannot reach its remote. Run `git fetch` in that project to see why |
| A teammate does not appear after they accepted | Both computers must run herdctrl. It looks every few minutes |
| No agent can take a task | Check that `claude` or `codex` runs in a terminal, and what you lend under **Settings** |
| macOS asks again for access to a folder after an update | Allow it. A build without a Developer ID counts as a new app each time |
| `herdctrl: command not found` | Linux: add `~/.local/bin` to your PATH. Mac: run the line under [Send a first task](#5-send-a-first-task). Windows: open a new terminal |

Everything herdctrl keeps is in `~/.herdctrl`. That folder holds your private key, so never send it to anyone.
