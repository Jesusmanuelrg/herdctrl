------------------------------ MODULE handoff ------------------------------
\* How one stopped session travels: to a teammate, back, or on to the next teammate.
\* Each action is one step that the code does at once: one push with a lease, or one file renamed into place.
\* A process can end between any two steps. SKILL.md says which code each action stands for.
EXTENDS Naturals, FiniteSets, TLC

CONSTANTS Old,         \* the names of the earlier mistakes to put back, or {}
          MaxTip,      \* how often one box can change
          Mates,       \* {"jan"} or {"jan", "ana"}. Each gets their own box, and ana is asked after jan
          Windows      \* the terminals in which one person can run the same command at once

Senders  == {"app", "cli"}           \* the watcher with its page, and a command in a terminal
\* saved is 1 when the box holds what a teammate has done so far. over: the sender took the task back with that.
None     == [tip |-> 0, claim |-> "", result |-> 0, ask |-> "", saved |-> 0, over |-> FALSE]

VARIABLES
  box,        \* the box of each teammate's task on the remote
  tips,       \* how many versions each box has had
  rec,        \* the sender's handoff file: its state, and the version it was written for
  files,      \* the newest result of each task that is in the sender's files
  branch,     \* the same for the local branch herdctrl-result/<id>
  mark,       \* the result that the applied file names
  s,          \* what each sender process is doing: step, task and the version it read
  w,          \* the same for each window where a teammate runs herdctrl take
  c,          \* the same for each window where the sender runs herdctrl continue
  arrived,    \* the newest result that ever reached the remote
  snatched    \* a task was taken away by itself from someone who had taken it

vars == <<box, tips, rec, files, branch, mark, s, w, c, arrived, snatched>>
sender == <<rec, files, branch, mark>>

Idle == [at |-> "idle", t |-> "jan", saw |-> None]

Init ==
  /\ box = [t \in Mates |-> None] /\ tips = [t \in Mates |-> 0]
  /\ rec = [t \in Mates |-> [state |-> "none", tip |-> 0]]
  /\ files = [t \in Mates |-> 0] /\ branch = [t \in Mates |-> 0] /\ mark = [t \in Mates |-> 0]
  /\ s = [p \in Senders |-> Idle]
  /\ w = [t \in Mates |-> [n \in Windows |-> Idle]]
  /\ c = [n \in Windows |-> Idle]
  /\ arrived = [t \in Mates |-> 0] /\ snatched = FALSE

\* git push --force-with-lease: it changes the box only when nobody else did since `saw`.
CanPush(t, saw) == box[t].tip = saw.tip /\ tips[t] < MaxTip
PushAll(t, claim, result, ask, saved, over) ==
  /\ box' = [box EXCEPT ![t] = [tip |-> tips[t] + 1, claim |-> claim, result |-> result, ask |-> ask, saved |-> saved, over |-> over]]
  /\ tips' = [tips EXCEPT ![t] = @ + 1]
PushWith(t, claim, result, ask, saved) == PushAll(t, claim, result, ask, saved, FALSE)
Push(t, claim, result) == PushWith(t, claim, result, "", 0)
Drop(t, tip) == box' = IF box[t].tip = tip THEN [box EXCEPT ![t] = None] ELSE box

Go(p, at, t, saw) == s' = [s EXCEPT ![p] = [at |-> at, t |-> t, saw |-> saw]]
Rest(p) == s' = [s EXCEPT ![p] = Idle]
Record(t, state, tip) == rec' = [rec EXCEPT ![t] = [state |-> state, tip |-> tip]]

------------------------------------------------------------------------------
\* The sender

StartSend(t) ==       \* app.send
  /\ s["app"].at = "idle" /\ rec[t].state \in {"none", "sending"}
  /\ t = "jan"        \* ana is asked only after jan, in AutoRecord
  /\ IF "send" \in Old THEN UNCHANGED rec ELSE Record(t, "sending", 0)
  /\ Go("app", "push task", t, box[t])
  /\ UNCHANGED <<box, tips, files, branch, mark, w, c, arrived, snatched>>
PushTask ==
  /\ s["app"].at = "push task"
  /\ LET t == s["app"].t IN
     /\ IF box[t].tip # 0 THEN UNCHANGED <<box, tips>>       \* it is there from an earlier try
        ELSE tips[t] < MaxTip /\ Push(t, "", 0)
     /\ Go("app", "record task", t, None)
  /\ UNCHANGED <<sender, w, c, arrived, snatched>>
RecordTask ==
  /\ s["app"].at = "record task" /\ Record(s["app"].t, "asked", 0) /\ Rest("app")
  /\ UNCHANGED <<box, tips, files, branch, mark, w, c, arrived, snatched>>

\* The watcher passes a task on when nobody took it in time, or when it was declined.
AutoSee(t) ==         \* watcher.lookAt, with the heads it read
  /\ s["app"].at = "idle"
  /\ rec[t].state = "asked" \/ (rec[t].state = "sending" /\ box[t].tip # 0)
  /\ box[t].result = 0 /\ box[t].claim # "taken"
  /\ Go("app", "auto drop", t, box[t])
  /\ UNCHANGED <<box, tips, sender, w, c, arrived, snatched>>
AutoDrop ==           \* app.withdraw with the version that the look saw
  /\ s["app"].at = "auto drop"
  /\ LET t == s["app"].t
         may == IF "auto" \in Old THEN box[t].result = 0 ELSE box[t].tip = s["app"].saw.tip IN
     IF may
     THEN /\ snatched' = (snatched \/ box[t].claim = "taken")
          /\ Drop(t, box[t].tip) /\ Go("app", "auto record", t, None)
     ELSE UNCHANGED <<box, snatched>> /\ Rest("app")
  /\ UNCHANGED <<tips, sender, w, c, arrived>>
AutoRecord ==
  /\ s["app"].at = "auto record"
  /\ Record(s["app"].t, "withdrawn", 0)
  /\ IF s["app"].t = "jan" /\ "ana" \in Mates /\ rec["ana"].state = "none" THEN Go("app", "auto next", "ana", None) ELSE Rest("app")
  /\ UNCHANGED <<box, tips, files, branch, mark, w, c, arrived, snatched>>
AutoNext ==           \* watcher.passOn, then as StartSend
  /\ s["app"].at = "auto next"
  /\ IF "send" \in Old THEN UNCHANGED rec ELSE Record("ana", "sending", 0)
  /\ Go("app", "push task", "ana", None)
  /\ UNCHANGED <<box, tips, files, branch, mark, w, c, arrived, snatched>>

See(p, t) ==          \* the person asks for withdraw, reply or back, or the watcher brings in the result of an open task by itself
  /\ s[p].at = "idle" /\ box[t].tip # 0
  /\ \/ box[t].result = 0 /\ rec[t].state \in {"asked", "sending"} /\ Go(p, "drop", t, box[t])
     \/ box[t].ask = "asked" /\ Go(p, "reply", t, box[t])
     \/ box[t].saved > 0 /\ Go(p, "take over", t, box[t])
     \/ box[t].result > 0 /\ Go(p, IF mark[t] = box[t].result THEN "record applied" ELSE "bring", t, box[t])
  /\ UNCHANGED <<box, tips, sender, w, c, arrived, snatched>>
Reply(p) ==           \* app.reply
  /\ s[p].at = "reply"
  /\ IF "reply" \in Old THEN box[s[p].t].tip # 0 /\ tips[s[p].t] < MaxTip /\ PushWith(s[p].t, "taken", 0, "replied", box[s[p].t].saved)
     ELSE IF CanPush(s[p].t, s[p].saw) THEN PushWith(s[p].t, "taken", 0, "replied", IF "forget" \in Old THEN 0 ELSE s[p].saw.saved) ELSE UNCHANGED <<box, tips>>
  /\ Rest(p)
  /\ UNCHANGED <<sender, w, c, arrived, snatched>>
TakeOver(p) ==        \* app.takeOver, only when a person says so. Then app.bring puts it in the files.
  /\ s[p].at = "take over"
  /\ LET t == s[p].t  saw == s[p].saw IN
     IF (IF "take over" \in Old THEN box[t].tip # 0 /\ tips[t] < MaxTip ELSE CanPush(t, saw))
     THEN /\ PushAll(t, saw.claim, saw.saved, "", 0, TRUE)
          /\ arrived' = [arrived EXCEPT ![t] = IF @ > saw.saved THEN @ ELSE saw.saved]
          /\ Go(p, "bring", t, box'[t])
     ELSE UNCHANGED <<box, tips, arrived>> /\ Rest(p)
  /\ UNCHANGED <<sender, w, c, snatched>>
Withdraw(p) ==
  /\ s[p].at = "drop" /\ Drop(s[p].t, s[p].saw.tip)
  /\ IF box[s[p].t].tip = s[p].saw.tip THEN Go(p, "record drop", s[p].t, None) ELSE Rest(p)
  /\ UNCHANGED <<tips, sender, w, c, arrived, snatched>>
RecordDrop(p) ==
  /\ s[p].at = "record drop" /\ Record(s[p].t, "withdrawn", 0) /\ Rest(p)
  /\ UNCHANGED <<box, tips, files, branch, mark, w, c, arrived, snatched>>
Apply(p) ==           \* app.bring, when the files are as they were sent. Else git apply refuses.
  /\ s[p].at = "bring" /\ files[s[p].t] \in {0, s[p].saw.result}
  /\ files' = [files EXCEPT ![s[p].t] = s[p].saw.result]
  /\ Go(p, "mark", s[p].t, s[p].saw)
  /\ UNCHANGED <<box, tips, rec, branch, mark, w, c, arrived, snatched>>
Mark(p) ==
  /\ s[p].at = "mark" /\ mark' = [mark EXCEPT ![s[p].t] = s[p].saw.result]
  /\ Go(p, "record applied", s[p].t, s[p].saw)
  /\ UNCHANGED <<box, tips, rec, files, branch, w, c, arrived, snatched>>
RecordApplied(p) ==
  /\ s[p].at = "record applied" /\ Record(s[p].t, "applied", s[p].saw.tip)
  /\ Go(p, "clean", s[p].t, s[p].saw)
  /\ UNCHANGED <<box, tips, files, branch, mark, w, c, arrived, snatched>>
Clean(p) ==
  /\ s[p].at = "clean" /\ Drop(s[p].t, s[p].saw.tip) /\ Rest(p)
  /\ UNCHANGED <<tips, sender, w, c, arrived, snatched>>
Keep(p) ==            \* app.bring, when the files changed: repo.keepAsBranch refuses to replace another result
  /\ s[p].at = "bring" /\ branch[s[p].t] \in {0, s[p].saw.result}
  /\ branch' = [branch EXCEPT ![s[p].t] = s[p].saw.result]
  /\ Go(p, "record kept", s[p].t, s[p].saw)
  /\ UNCHANGED <<box, tips, rec, files, mark, w, c, arrived, snatched>>
RecordKept(p) ==
  /\ s[p].at = "record kept" /\ Record(s[p].t, "kept", s[p].saw.tip) /\ Rest(p)
  /\ UNCHANGED <<box, tips, files, branch, mark, w, c, arrived, snatched>>
RenameBranch(t) ==    \* the person looked at a kept result and moved it away
  /\ branch[t] # 0 /\ files[t] < branch[t] /\ rec[t].state = "kept"
  /\ files' = [files EXCEPT ![t] = branch[t]] /\ branch' = [branch EXCEPT ![t] = 0]
  /\ UNCHANGED <<box, tips, rec, mark, s, w, c, arrived, snatched>>

SeeFinish(p, t) ==    \* app.finish of a kept result
  /\ s[p].at = "idle" /\ rec[t].state = "kept"
  /\ IF "finish" \in Old THEN Go(p, "finish drop", t, box[t])
     ELSE box[t].tip \in {0, rec[t].tip} /\ Go(p, "finish drop", t, box[t])
  /\ UNCHANGED <<box, tips, sender, w, c, arrived, snatched>>
FinishDrop(p) ==
  /\ s[p].at = "finish drop" /\ Drop(s[p].t, s[p].saw.tip)
  /\ IF box[s[p].t].tip = s[p].saw.tip THEN Go(p, "record close", s[p].t, None) ELSE Rest(p)
  /\ UNCHANGED <<tips, sender, w, c, arrived, snatched>>
RecordClose(p) ==
  /\ s[p].at = "record close" /\ Record(s[p].t, "closed", rec[s[p].t].tip) /\ Rest(p)
  /\ UNCHANGED <<box, tips, files, branch, mark, w, c, arrived, snatched>>

LookClean(t) ==       \* watcher.lookAt removes a box whose result is in the files
  /\ s["app"].at = "idle" /\ rec[t].state \in {"applied", "closed"}
  /\ box[t].tip # 0 /\ box[t].result \in {0, mark[t]}
  /\ Go("app", "clean", t, box[t])
  /\ UNCHANGED <<box, tips, sender, w, c, arrived, snatched>>

------------------------------------------------------------------------------
\* A teammate

Working(t) == {n \in Windows : w[t][n].at \in {"claim", "run"}}

Take(t, n) ==         \* app.take up to its start question, holding app.only
  /\ w[t][n].at = "idle" /\ box[t].tip # 0
  /\ "go on" \in Old \/ ~box[t].over
  /\ "take" \in Old \/ Working(t) = {}
  /\ w' = [w EXCEPT ![t][n] = [at |-> IF box[t].claim = "taken" THEN "run" ELSE "claim", t |-> t, saw |-> box[t]]]
  /\ UNCHANGED <<box, tips, sender, s, c, arrived, snatched>>
Claim(t, n) ==        \* app.answer
  /\ w[t][n].at = "claim"
  /\ IF CanPush(t, w[t][n].saw)
     THEN /\ PushWith(t, "taken", 0, "", w[t][n].saw.saved)
          /\ w' = [w EXCEPT ![t][n] = [at |-> "run", t |-> t, saw |-> box'[t]]]
     ELSE UNCHANGED <<box, tips>> /\ w' = [w EXCEPT ![t][n] = Idle]
  /\ UNCHANGED <<sender, s, c, arrived, snatched>>
Save(t, n) ==         \* app.save, while the agent runs. The answer to the push can get lost on its way.
  /\ w[t][n].at = "run" /\ w[t][n].saw.result = 0 /\ CanPush(t, w[t][n].saw)
  /\ PushWith(t, "taken", 0, w[t][n].saw.ask, 1)
  /\ w' = [w EXCEPT ![t][n].saw = box'[t]] \/ UNCHANGED w
  /\ UNCHANGED <<sender, s, c, arrived, snatched>>
LookAgain(t, n) ==    \* app.lookAgain, when a push failed or there was nothing to save
  /\ w[t][n].at = "run" /\ box[t].tip # w[t][n].saw.tip
  /\ IF box[t].claim = "taken" /\ box[t].result = w[t][n].saw.result
     THEN w' = [w EXCEPT ![t][n].saw = box[t]]       \* the sender only answered, or the push did arrive
     ELSE w' = [w EXCEPT ![t][n] = Idle]             \* the task is over here, and the agent stops
  /\ UNCHANGED <<box, tips, sender, s, c, arrived, snatched>>
SendBack(t, n) ==
  /\ w[t][n].at = "run" /\ CanPush(t, w[t][n].saw)
  /\ LET result == w[t][n].saw.result + w[t][n].saw.saved + 1 IN     \* It holds more than what was saved.
     Push(t, "taken", result) /\ arrived' = [arrived EXCEPT ![t] = result]
  /\ w' = [w EXCEPT ![t][n] = Idle]
  /\ UNCHANGED <<sender, s, c, snatched>>
Ask(t, n) ==          \* app.askSender, when nobody is at the teammate's computer. Then this run ends.
  /\ w[t][n].at = "run" /\ w[t][n].saw.result = 0 /\ CanPush(t, w[t][n].saw)
  /\ \E saved \in {w[t][n].saw.saved, 1} : PushWith(t, "taken", 0, "asked", saved)
  /\ w' = [w EXCEPT ![t][n] = Idle]
  /\ UNCHANGED <<sender, s, c, arrived, snatched>>
Decline(t) ==         \* server.do "decline", also to give a task back. Its read and push share one lease.
  /\ box[t].tip # 0 /\ tips[t] < MaxTip /\ box[t].claim # "declined"
  /\ "decline" \in Old \/ box[t].result = 0
  /\ PushWith(t, "declined", 0, "", box[t].saved)
  /\ UNCHANGED <<sender, s, w, c, arrived, snatched>>

------------------------------------------------------------------------------
\* The sender goes on in their own session: app.goOn, holding app.only

Continue(n, t) ==
  /\ c[n].at = "idle" /\ rec[t].state = "applied"
  /\ "continue" \in Old \/ \A m \in Windows : c[m].at = "idle"
  /\ c' = [c EXCEPT ![n] = [at |-> "close", t |-> t, saw |-> None]]
  /\ UNCHANGED <<box, tips, sender, s, w, arrived, snatched>>
CloseAndOpen(n) ==
  /\ c[n].at = "close" /\ Record(c[n].t, "closed", rec[c[n].t].tip)
  /\ c' = [c EXCEPT ![n].at = "open"]
  /\ UNCHANGED <<box, tips, files, branch, mark, s, w, arrived, snatched>>

------------------------------------------------------------------------------
\* Any process can end at any point. Nothing it held in memory is left.
Crash ==
  \/ \E p \in Senders : s[p].at # "idle" /\ Rest(p) /\ UNCHANGED <<w, c>>
  \/ \E t \in Mates, n \in Windows : w[t][n].at # "idle" /\ w' = [w EXCEPT ![t][n] = Idle] /\ UNCHANGED <<s, c>>
  \/ \E n \in Windows : c[n].at # "idle" /\ c' = [c EXCEPT ![n] = Idle] /\ UNCHANGED <<s, w>>

Next ==
  \/ \E t \in Mates : StartSend(t) \/ AutoSee(t) \/ RenameBranch(t) \/ LookClean(t) \/ Decline(t)
  \/ PushTask \/ RecordTask \/ AutoDrop \/ AutoRecord \/ AutoNext
  \/ \E p \in Senders : \/ \E t \in Mates : See(p, t) \/ SeeFinish(p, t)
                        \/ Withdraw(p) \/ Reply(p) \/ TakeOver(p) \/ RecordDrop(p) \/ Apply(p) \/ Mark(p) \/ RecordApplied(p) \/ Clean(p)
                        \/ Keep(p) \/ RecordKept(p) \/ FinishDrop(p) \/ RecordClose(p)
  \/ \E t \in Mates, n \in Windows : Take(t, n) \/ Claim(t, n) \/ Save(t, n) \/ LookAgain(t, n) \/ SendBack(t, n) \/ Ask(t, n)
  \/ \E n \in Windows : CloseAndOpen(n) \/ \E t \in Mates : Continue(n, t)
  \/ Crash /\ UNCHANGED <<box, tips, sender, arrived, snatched>>

Spec == Init /\ [][Next]_vars

------------------------------------------------------------------------------
\* A result that reached the remote is still there, or the sender has it. A newer one holds the older one.
NoResultLost == \A t \in Mates : arrived[t] <= box[t].result \/ arrived[t] <= files[t] \/ arrived[t] <= branch[t]
\* The watcher never takes a task away from someone who took it.
TakenStays == ~snatched
\* Two agents never work in one copy, and never go on in one session.
OneAgentPerCopy == \A t \in Mates : Cardinality({n \in Windows : w[t][n].at = "run"}) <= 1
OneContinue == \A n, m \in Windows : n # m => ~(c[n].at = "open" /\ c[m].at = "open" /\ c[n].t = c[m].t)
\* The sender knows about every task that a teammate can see, also after a crash.
NoForgottenTask == \A t \in Mates : box[t].tip # 0 =>
    rec[t].state # "none" \/ (s["app"].at \in {"push task", "record task"} /\ s["app"].t = t)
\* One session is never with two teammates at once.
OneTeammate == Cardinality({t \in Mates : box[t].claim = "taken"}) <= 1
\* What was saved stays in the box until a result is there, whoever changes the box.
SavedStays == [][\A t \in Mates : box[t].saved > 0 /\ box'[t].tip # 0 => box'[t].saved > 0 \/ box'[t].result > 0]_vars
\* Once the sender took a task back with what is done, the teammate never changes its box.
TakeOverStays == [][\A t \in Mates : box[t].over /\ box'[t].tip # 0 => box'[t].over]_vars

SameWindows == Permutations(Windows)
=============================================================================
