---
name: verify-handoff
description: Checks every order of events in herdctrl's hand-off, crashes included, with a TLA+ model. Use after changing how a task is sent, taken, declined, returned, applied, asked about, answered, withdrawn, saved, taken back with what is done, closed or continued (pass.go, take.go, save.go, auto.go, back.go, continue.go, handoff.go, parcel.go, or lookAt and lookAtMine in watch.go).
---

# Verify the hand-off

A task is changed by two people on two computers, by the watcher and by commands in terminals, and any of them can end at any moment. Tests try a few orders of these steps. `handoff.tla` tries all of them.

## Run it

```
.claude/skills/verify-handoff/check.sh
go test -run 'Newer|SentResult|OneWindow|DuringALook|WhileSending|FromAfar|Taking|Save|Reply' .
```

The first needs Docker or Java 11. It checks the model, then puts six earlier mistakes and four made-up ones, `reply`, `take over`, `go on` and `forget`, in one at a time and expects each to break its promise. The second tries the same on the real program.

## The promises

| Name in the model | Promise | If it breaks |
|---|---|---|
| `NoResultLost` | A result that reached the remote is still there, or the sender has it | A teammate's work is gone |
| `TakenStays` | The watcher never takes a task away from someone who took it | A teammate works for nothing, and a second one does the same work |
| `OneTeammate` | One session is never with two teammates at once | The same |
| `OneAgentPerCopy` | Two agents never work in one copy | They overwrite each other |
| `OneContinue` | Two windows never go on in one session | The same |
| `SavedStays` | What was saved stays in the box until there is a result | The sender cannot get it when the taker's computer dies |
| `TakeOverStays` | After the sender took a task back with what is done, the teammate never changes its box | The sender's choice is undone |
| `NoForgottenTask` | The sender knows every task a teammate can see | The result comes back and nothing shows it |

## Which code each step stands for

| Step in the model | Code |
|---|---|
| `Push`, `Drop` | `change` and `drop` of a `carrier`: `repo` in `git.go`, where the lease makes each of them one step, and `onLine` in `line.go`, where the version does |
| `StartSend`, `PushTask`, `RecordTask` | `app.send` in `pass.go` |
| `AutoSee`, `AutoDrop`, `AutoRecord`, `AutoNext` | `app.lookAtMine` in `watch.go` and `app.passOn` in `handoff.go`, `app.withdraw` with `seen`, also from `lookAtStops` after my reset |
| `See`, `Withdraw`, `RecordDrop` | `app.withdraw` without `seen` |
| `Apply`, `Mark`, `RecordApplied`, `Clean`, `Keep`, `RecordKept` | `app.bring` and `repo.keepAsBranch` in `back.go`, from a person (`app.takeBack` in `save.go`) or from `app.putBack` |
| `SeeFinish`, `FinishDrop`, `RecordClose` | `app.finish` in `handoff.go` |
| `LookClean` | the case "applied" or "closed" in `app.lookAtMine` |
| `Take`, `Claim`, `SendBack` | `app.take`, `app.handIn` and `app.answer` in `take.go`, from a person or from `server.drive`, `app.only` in `handoff.go` |
| `Ask`, `Reply` | `app.askSender` and `app.reply` in `auto.go` |
| `Save`, `LookAgain`, `TakeOver` | `app.save` and `app.takeOver` in `save.go`, `app.lookAgain` (also from `app.put`) in `parcel.go` |
| `Decline` | "decline" in `orders` in `orders.go`, and `app.answer` in `watcher.lookAtTheirs` and `server.giveUp` |
| `Continue`, `CloseAndOpen` | `app.goOn` in `continue.go` |
| `Crash` | any of these processes ends between two steps |

The model described this code when this file was last changed. To see what changed since then:

```
git diff "$(git log -1 --format=%H -- .claude/skills/verify-handoff)" -- cmd/herdctrl/{pass,take,save,auto,back,continue,handoff,parcel,watch,orders,git,carrier,line}.go
```

## After a change

1. Find the changed code in the table. If a step now reads or writes something else, or steps changed places, change the model the same way first, and only then run it.
2. If a promise breaks, read the trace from the top. Each state names the step that led to it. Find those steps in the code. If the code can do them in that order, it is a bug in the code. If it cannot, the model is wrong. Say which, and never weaken a promise to make it pass.
3. For a bug, add its name to `Old` in the step you fixed and a line to `check.sh`, so the check keeps proving that it can fail.
4. The `/statechart` skill of pstack draws the model and tells a trace in plain words.

## What it covers and what it does not

One session, one or two teammates, two windows for each person with one teammate, up to 5 versions of a box with one teammate and 3 with two. It does not cover a pass by hand in the same second as one by itself, how patches are applied, what is inside a box, the share a person lends, the text of a question, two computers of one person on the line (`errHeld`), or the person's own agent that goes on after a stop or a reset, which holds the same lock as `Continue`.
