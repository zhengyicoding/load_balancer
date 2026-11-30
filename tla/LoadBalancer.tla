---------------------------- MODULE LoadBalancer ----------------------------
(***************************************************************************)
(* The load balancer's routing, health and retry logic (M7), with panic   *)
(* mode and re-addressing (M8.5).                                          *)
(*                                                                         *)
(* Each action models one piece of Go code; docs/ARCHITECTURE.md "TLA+     *)
(* model (M7)" has the action -> Go table and the abstractions:            *)
(*   - the ring is a fixed preference order per session (Pref);            *)
(*   - time is gone: probes, passive reports and window expiry may happen  *)
(*     at any moment (Expire models an entry aging past the 5 s window);   *)
(*   - "assignment" is the operator Target, because the Go selector is a   *)
(*     pure function of the health snapshot and keeps no per-session state.*)
(*   - panic mode is the operator Panic, a function of view and adm, as    *)
(*     the Go snapshot computes it when it is built.                       *)
(*                                                                         *)
(* Safety properties are action properties: they look at one step (the     *)
(* state before and after it), so the model needs no event history.        *)
(***************************************************************************)
EXTENDS Naturals, Sequences, FiniteSets, TLC

CONSTANTS
    Backends,      \* backend ids
    Sessions,      \* session keys
    Pref,          \* Pref[s]: the order walk() visits owners for s's key
    RetryEnabled,  \* retry.enabled
    MaxInflight,   \* number of request slots
    None,          \* "no backend" / empty slot
    PanicPct,      \* health.panic_threshold in percent; 0 disables panic mode
    Bug            \* "none", or a deliberate mutation (see the Mutations note)

ASSUME
    /\ Pref \in [Sessions -> Seq(Backends)]
    /\ \A s \in Sessions : Len(Pref[s]) = Cardinality(Backends)
                           /\ {Pref[s][k] : k \in 1..Len(Pref[s])} = Backends
    /\ RetryEnabled \in BOOLEAN
    /\ MaxInflight \in Nat
    /\ None \notin Backends
    /\ PanicPct \in 0..100
    /\ Bug \in {"none", "anytarget", "routedown", "brokenok",
                "panicabove", "panicall", "nopanic", "keepadm"}

(* Mutations, used only by tla/tlc.sh to show each property catches a bug: *)
(*   anytarget: Route picks any routable backend, not Target(s)            *)
(*   routedown: selection treats DOWN as routable                          *)
(*   brokenok:  Complete answers 200 on a connection severed by a crash    *)
(*   panicabove: panic triggers with one more routable backend than the    *)
(*              threshold allows                                           *)
(*   panicall:  panic routes over every backend, admitted or not           *)
(*   nopanic:   selection ignores panic mode                               *)
(*   keepadm:   Readdress keeps the backend's admission                    *)
(* (Retry off is RetryEnabled = FALSE, LoadBalancerBuggy.cfg.)              *)

\* Thresholds from internal/health/state.go.
DownAfter == 2   \* consecutive failed probes: UP/SUSPECT -> DOWN
UpAfter   == 3   \* consecutive good probes: DOWN -> ... -> UP
PassiveN  == 3   \* passive failures within the window -> DOWN

States   == {"UP", "SUSPECT", "DOWN", "RECOVERING"}
\* pool.State.Routable: UP and SUSPECT get traffic, DOWN and RECOVERING don't.
Routable == {"UP", "SUSPECT"}

Slots  == 1..MaxInflight
Phases == {"dial", "sent", "broken", "retry"}
Req    == [s : Sessions, b : Backends, att : 1..2, rt : BOOLEAN, ph : Phases]

VARIABLES
    alive,     \* ground truth: is the backend process up?
    view,      \* the LB's published health state per backend
    cnt,       \* tracker counters: fails, oks, p (unexpired passive failures)
    adm,       \* Tracker.Admitted: UP since the backend was added/re-addressed
    upSinceAddr, \* ghost: same meaning as adm, kept independently, so a bug
               \* in adm's bookkeeping (Bug = "keepadm") is caught
    probeOK,   \* a 2xx probe result sampled but not yet delivered
    inflight,  \* request slots: None, or a request attempt
    rsp        \* status code the client got in this step: "none", "200", "502"

vars == <<alive, view, cnt, adm, upSinceAddr, probeOK, inflight, rsp>>

----------------------------------------------------------------------------
(* Panic mode: pool.PanicMode, computed per snapshot (M8.5).              *)

AdmSet(a)      == {b \in Backends : a[b]}
RoutableSet(v) == {b \in Backends : v[b] \in Routable}

\* Fewer than PanicPct % of the admitted backends are routable. Integer
\* arithmetic, as in Go: exactly at the threshold is not panic.
Panic(v, a) ==
    LET nA == Cardinality(AdmSet(a))  nR == Cardinality(RoutableSet(v)) IN
    nA > 0 /\ nR * 100 < PanicPct * nA

\* The panic test the selection uses (differs from Panic only in mutations).
\* panicabove: (nR - 1) * 100 < PanicPct * nA, written without subtraction.
SelPanic(v, a) ==
    LET nA == Cardinality(AdmSet(a))  nR == Cardinality(RoutableSet(v)) IN
    CASE Bug = "nopanic"    -> FALSE
      [] Bug = "panicabove" -> nA > 0 /\ nR * 100 < PanicPct * nA + 100
      [] OTHER              -> Panic(v, a)

----------------------------------------------------------------------------
(* Selection: proxy.HashRing (walk in internal/proxy/selector.go).         *)

SelRoutable == IF Bug = "routedown" THEN Routable \cup {"DOWN"} ELSE Routable
SelRoutableSet(v) == {b \in Backends : v[b] \in SelRoutable}

\* Snapshot.Selectable: routable, or in panic every admitted backend.
SelSet(v, a) ==
    IF SelPanic(v, a)
    THEN IF Bug = "panicall" THEN Backends ELSE AdmSet(a)
    ELSE SelRoutableSet(v)

Pos(s, b) == CHOOSE k \in 1..Len(Pref[s]) : Pref[s][k] = b

\* First backend in order o, from position k on, that is in set S and is not
\* skip: walk's loop over Ring.Next.
RECURSIVE Walk(_, _, _, _)
Walk(o, k, S, skip) ==
    IF k > Len(o) THEN None
    ELSE IF o[k] \in S /\ o[k] # skip THEN o[k]
    ELSE Walk(o, k + 1, S, skip)

FirstIn(s, S, skip) == Walk(Pref[s], 1, S, skip)

\* HashRing.Select: the session's assignment under view v and admission a.
TargetV(s, v, a) == FirstIn(s, SelSet(v, a), None)
Target(s)        == TargetV(s, view, adm)
\* HashRing.Retry: the first routable backend for s other than the failed
\* one; in panic with none, the first selectable (admitted) one.
RetryTarget(s, failed) ==
    LET t == FirstIn(s, SelRoutableSet(view), failed) IN
    IF t # None \/ ~SelPanic(view, adm) THEN t
    ELSE FirstIn(s, SelSet(view, adm), failed)

----------------------------------------------------------------------------
(* Health: health.Step (internal/health/state.go), one case per row.       *)

Down == [st |-> "DOWN", fails |-> 0, oks |-> 0, p |-> 0]  \* clears every counter
Tr(b) == [st |-> view[b]] @@ cnt[b]

StepProbeOK(t) ==
    CASE t.st \in {"UP", "SUSPECT"} -> [t EXCEPT !.st = "UP", !.fails = 0]
      [] t.st = "DOWN"              -> [t EXCEPT !.st = "RECOVERING", !.oks = 1]
      [] t.st = "RECOVERING"        ->
            IF t.oks + 1 >= UpAfter
            THEN [t EXCEPT !.st = "UP", !.oks = 0, !.fails = 0]
            ELSE [t EXCEPT !.oks = t.oks + 1]

StepProbeFail(t) ==
    CASE t.st \in {"UP", "SUSPECT"} ->
            IF t.fails + 1 >= DownAfter THEN Down
            ELSE [t EXCEPT !.st = "SUSPECT", !.fails = t.fails + 1]
      [] t.st = "RECOVERING"        -> Down
      [] t.st = "DOWN"              -> t

\* Ignored in DOWN and RECOVERING. The window (p) survives SUSPECT -> UP.
StepPassive(t) ==
    IF t.st \in {"UP", "SUSPECT"}
    THEN IF t.p + 1 >= PassiveN THEN Down
         ELSE [t EXCEPT !.st = "SUSPECT", !.p = t.p + 1]
    ELSE t

\* Apply tracker t2 to backend b (Checker.publish via
\* Snapshot.WithHealthAdmitted). Step sets Admitted on reaching UP and never
\* clears it; the ghost upSinceAddr has its own update.
SetTr(b, t2) ==
    /\ view' = [view EXCEPT ![b] = t2.st]
    /\ cnt'  = [cnt  EXCEPT ![b] = [fails |-> t2.fails, oks |-> t2.oks, p |-> t2.p]]
    /\ adm'  = [adm  EXCEPT ![b] = @ \/ t2.st = "UP"]
    /\ upSinceAddr' = [upSinceAddr EXCEPT ![b] = @ \/ t2.st = "UP"]

----------------------------------------------------------------------------
Init ==
    /\ alive \in [Backends -> BOOLEAN]               \* static backends start UP even if dead
    /\ view \in [Backends -> {"UP", "RECOVERING"}]   \* RECOVERING: added by discovery
    /\ cnt = [b \in Backends |-> [fails |-> 0, oks |-> 0, p |-> 0]]
    /\ adm = [b \in Backends |-> view[b] = "UP"]          \* static backends start admitted
    /\ upSinceAddr = [b \in Backends |-> view[b] = "UP"]
    /\ probeOK = [b \in Backends |-> FALSE]
    /\ inflight = [i \in Slots |-> None]
    /\ rsp = "none"

(* Environment: docker kill / restart. A crash severs every connected      *)
(* request on b; it can no longer succeed, even if b comes back.           *)
Crash(b) ==
    /\ alive[b]
    /\ alive' = [alive EXCEPT ![b] = FALSE]
    /\ inflight' = [i \in Slots |->
                      IF inflight[i] # None /\ inflight[i].b = b /\ inflight[i].ph = "sent"
                      THEN [inflight[i] EXCEPT !.ph = "broken"]
                      ELSE inflight[i]]
    /\ rsp' = "none"
    /\ UNCHANGED <<view, cnt, adm, upSinceAddr, probeOK>>

Recover(b) ==
    /\ ~alive[b]
    /\ alive' = [alive EXCEPT ![b] = TRUE]
    /\ rsp' = "none"
    /\ UNCHANGED <<view, cnt, adm, upSinceAddr, probeOK, inflight>>

(* probeLoop: a GET /healthz that returned 2xx. Its result is delivered    *)
(* later and may be stale (b can crash in between). One prober goroutine   *)
(* per backend and an unbuffered channel: at most one result outstanding.  *)
ProbeSample(b) ==
    /\ alive[b] /\ ~probeOK[b]
    /\ probeOK' = [probeOK EXCEPT ![b] = TRUE]
    /\ rsp' = "none"
    /\ UNCHANGED <<alive, view, cnt, adm, upSinceAddr, inflight>>

(* Checker.handleProbe -> Step(ProbeOK | ProbeFail). A failed probe can    *)
(* arrive at any time (timeout, non-2xx, refused), also from a live b.     *)
Probe(b) ==
    /\ \/ /\ probeOK[b]
          /\ SetTr(b, StepProbeOK(Tr(b)))
          /\ probeOK' = [probeOK EXCEPT ![b] = FALSE]
       \/ /\ ~probeOK[b]
          /\ SetTr(b, StepProbeFail(Tr(b)))
          /\ UNCHANGED probeOK
    /\ rsp' = "none"
    /\ UNCHANGED <<alive, inflight>>

(* Checker.ReportFailure -> Step(PassiveFail). Enabled at any time for any *)
(* b: covers reports from failed requests (async, possibly late or dropped *)
(* by the non-blocking channel) and 502/503/504 from live backends.        *)
PassiveFail(b) ==
    /\ SetTr(b, StepPassive(Tr(b)))
    /\ rsp' = "none"
    /\ UNCHANGED <<alive, probeOK, inflight>>

(* Time passes: the oldest passive failure leaves the 5 s window.          *)
Expire(b) ==
    /\ cnt[b].p > 0
    /\ cnt' = [cnt EXCEPT ![b].p = @ - 1]
    /\ rsp' = "none"
    /\ UNCHANGED <<alive, view, adm, upSinceAddr, probeOK, inflight>>

(* Discovery (M6): same ID, new address. Checker.applyMembership treats it *)
(* as a new host: a new tracker (RECOVERING, counters and admission        *)
(* cleared) and a new prober whose generation makes the old prober's       *)
(* outstanding result stale (probeOK cleared). The new host may be up or   *)
(* not. Abstraction: a request already sent to the old host finishes there *)
(* in Go; here it is severed like a crash (an over-approximation: more     *)
(* 502s). A request still dialing dials the new host.                      *)
Readdress(b) ==
    /\ \E up \in BOOLEAN : alive' = [alive EXCEPT ![b] = up]
    /\ view' = [view EXCEPT ![b] = "RECOVERING"]
    /\ cnt' = [cnt EXCEPT ![b] = [fails |-> 0, oks |-> 0, p |-> 0]]
    /\ adm' = IF Bug = "keepadm" THEN adm ELSE [adm EXCEPT ![b] = FALSE]
    /\ upSinceAddr' = [upSinceAddr EXCEPT ![b] = FALSE]
    /\ probeOK' = [probeOK EXCEPT ![b] = FALSE]
    /\ inflight' = [i \in Slots |->
                      IF inflight[i] # None /\ inflight[i].b = b /\ inflight[i].ph = "sent"
                      THEN [inflight[i] EXCEPT !.ph = "broken"]
                      ELSE inflight[i]]
    /\ rsp' = "none"

(* Handler.ServeHTTP: pool.Load + Selector.Select. rt: the request is      *)
(* retryable (method in retry.methods and ContentLength == 0). When        *)
(* Target(s) = None the client gets 503 and no state changes, so that      *)
(* branch is a stuttering step and is left out.                            *)
Route(s, i) ==
    /\ inflight[i] = None
    /\ Target(s) # None
    /\ \E rt \in BOOLEAN, t \in IF Bug = "anytarget"
                                THEN SelSet(view, adm)
                                ELSE {Target(s)} :
         inflight' = [inflight EXCEPT ![i] =
                        [s |-> s, b |-> t, att |-> 1, rt |-> rt, ph |-> "dial"]]
    /\ rsp' = "none"
    /\ UNCHANGED <<alive, view, cnt, adm, upSinceAddr, probeOK>>

(* Transport dial. Connected: the request is sent. Dial error (isDialError):*)
(* nothing was sent; ErrorHandler flags a retry if the attempt is          *)
(* retryable, else the client gets 502.                                    *)
Dial(i) ==
    LET r == inflight[i] IN
    /\ r # None /\ r.ph = "dial"
    /\ IF alive[r.b]
       THEN /\ inflight' = [inflight EXCEPT ![i].ph = "sent"]
            /\ rsp' = "none"
       ELSE IF RetryEnabled /\ r.rt /\ r.att = 1
            THEN /\ inflight' = [inflight EXCEPT ![i].ph = "retry"]
                 /\ rsp' = "none"
            ELSE /\ inflight' = [inflight EXCEPT ![i] = None]
                 /\ rsp' = "502"
    /\ UNCHANGED <<alive, view, cnt, adm, upSinceAddr, probeOK>>

(* The aw.retry branch: reload the snapshot, HashRing.Retry. The second    *)
(* attempt is never retryable. No other routable backend: 502.             *)
Retry(i) ==
    LET r == inflight[i]
        t == RetryTarget(r.s, r.b)
    IN
    /\ r # None /\ r.ph = "retry"
    /\ IF t = None
       THEN /\ inflight' = [inflight EXCEPT ![i] = None]
            /\ rsp' = "502"
       ELSE /\ inflight' = [inflight EXCEPT ![i] =
                              [s |-> r.s, b |-> t, att |-> 2, rt |-> FALSE, ph |-> "dial"]]
            /\ rsp' = "none"
    /\ UNCHANGED <<alive, view, cnt, adm, upSinceAddr, probeOK>>

(* The response: ModifyResponse (200), or ErrorHandler for an error on an  *)
(* established connection (reset, EOF): 502, never retried.                *)
Complete(i) ==
    LET r == inflight[i] IN
    /\ r # None /\ r.ph \in {"sent", "broken"}
    /\ inflight' = [inflight EXCEPT ![i] = None]
    /\ rsp' = IF r.ph = "sent" \/ Bug = "brokenok" THEN "200" ELSE "502"
    /\ UNCHANGED <<alive, view, cnt, adm, upSinceAddr, probeOK>>

Next ==
    \/ \E b \in Backends :
          Crash(b) \/ Recover(b) \/ ProbeSample(b) \/ Probe(b)
          \/ PassiveFail(b) \/ Expire(b) \/ Readdress(b)
    \/ \E s \in Sessions, i \in Slots : Route(s, i)
    \/ \E i \in Slots : Dial(i) \/ Retry(i) \/ Complete(i)

(* Fairness: probers are ticker loops with a timeout, Checker.Run always   *)
(* drains their channel, and dial_timeout / response_header_timeout bound  *)
(* each request phase. The environment (crashes, restarts, new requests,   *)
(* passive reports, the passage of time, re-addressing) gets no fairness.  *)
ReqFairness  == \A i \in Slots : WF_vars(Dial(i)) /\ WF_vars(Retry(i)) /\ WF_vars(Complete(i))
Fairness ==
    /\ \A b \in Backends : WF_vars(ProbeSample(b)) /\ WF_vars(Probe(b))
    /\ ReqFairness

Spec == Init /\ [][Next]_vars /\ Fairness

(* Liveness mutation, used only by tla/tlc.sh: no weak fairness on Probe,  *)
(* so a prober may stop delivering results. CrashDetected must fail.       *)
SpecNoProbeFairness ==
    Init /\ [][Next]_vars
         /\ \A b \in Backends : WF_vars(ProbeSample(b))
         /\ ReqFairness

----------------------------------------------------------------------------
(* Step predicates used by the properties. r is the slot before the step.  *)

\* Slot i gets a new attempt: a first dispatch (Route) or a retry.
Dispatched(i) ==
    /\ inflight'[i] # None /\ inflight'[i].ph = "dial"
    /\ (inflight[i] = None \/ inflight[i].ph = "retry")

\* Slot i is answered in this step with status code c.
Answered(i, c) == inflight[i] # None /\ inflight'[i] = None /\ rsp' = c

\* The answer is the first attempt's dial error: answered from "dial"
\* (no retry) or from "retry" (no retry target).
DialErrorAnswer(i) ==
    Answered(i, "502") /\ inflight[i].att = 1 /\ inflight[i].ph \in {"dial", "retry"}

OtherRoutable(b) == \E c \in Backends \ {b} : view[c] \in Routable

----------------------------------------------------------------------------
(* Properties. They use the real Routable, never SelRoutable.              *)

TypeOK ==
    /\ alive \in [Backends -> BOOLEAN]
    /\ view \in [Backends -> States]
    /\ cnt \in [Backends -> [fails : 0..DownAfter - 1, oks : 0..UpAfter - 1, p : 0..PassiveN - 1]]
    /\ adm \in [Backends -> BOOLEAN]
    /\ upSinceAddr \in [Backends -> BOOLEAN]
    /\ probeOK \in [Backends -> BOOLEAN]
    /\ inflight \in [Slots -> Req \cup {None}]
    /\ rsp \in {"none", "200", "502"}

\* Every routable backend is admitted (pool.Snapshot forces it too).
RoutableAdmitted == \A b \in Backends : view[b] \in Routable => adm[b]

\* Admission is earned again after a new address (checked against the ghost).
AdmittedImpliesUp == \A b \in Backends : adm[b] => upSinceAddr[b]

\* A request is only dispatched (Select or Retry, from the snapshot it read)
\* to a backend whose view is UP or SUSPECT, unless panic held in that view
\* at dispatch time, and then only to an admitted backend.
NeverRouteToDown ==
    [][\A i \in Slots : Dispatched(i) =>
          LET b == inflight'[i].b IN
          view[b] \in Routable \/ (Panic(view, adm) /\ adm[b])]_vars

\* No request is ever dispatched to a backend that has not been UP since it
\* was added or re-addressed (SPEC.md 4.4), panic mode included.
NeverRouteToUnadmitted ==
    [][\A i \in Slots : Dispatched(i) => adm[inflight'[i].b]]_vars

\* In panic mode, a first attempt goes to the session's first admitted
\* backend in ring order, whatever its health (the ring over all admitted
\* backends).
PanicRoutesToOwner ==
    [][\A i \in Slots : (Dispatched(i) /\ inflight'[i].att = 1 /\ Panic(view, adm))
          => inflight'[i].b = FirstIn(inflight'[i].s, AdmSet(adm), None)]_vars

\* No request succeeds on a dead backend, nor on a connection that a crash
\* severed (even if the backend has restarted since).
NeverCompleteOnDead ==
    [][\A i \in Slots : Answered(i, "200") =>
          inflight[i].ph = "sent" /\ alive[inflight[i].b]]_vars

\* A retryable request whose first attempt failed to dial reaches the client
\* as an error only if, in the view the LB read for the retry, no backend
\* other than the failed one was routable. (A second attempt's failure may
\* reach the client: retry is once. Witness W12 shows it.)
RetryCoversDialFailure ==
    [][\A i \in Slots : (DialErrorAnswer(i) /\ inflight[i].rt) =>
          ~OtherRoutable(inflight[i].b)]_vars

\* Session affinity: (1) a new request is routed to the session's
\* assignment Target(s); (2) the assignment changes only if the assigned
\* backend became unroutable, or a backend earlier in Pref[s] became
\* routable again (failback to the ring owner).
AffinityHolds ==
    [][ /\ \A i \in Slots : (Dispatched(i) /\ inflight'[i].att = 1)
                               => inflight'[i].b = Target(inflight'[i].s)
        /\ \A s \in Sessions :
             LET a == TargetV(s, view, adm)  a2 == TargetV(s, view', adm') IN
             (a # None /\ a2 # a) =>
                 \/ view'[a] \notin Routable
                 \/ (a2 # None /\ Pos(s, a2) < Pos(s, a))
      ]_vars

\* Liveness: a crashed backend is eventually marked DOWN, unless it comes
\* back first.
CrashDetected ==
    \A b \in Backends : ~alive[b] ~> (view[b] = "DOWN" \/ alive[b])

\* Every request gets an answer.
RequestsAnswered ==
    \A i \in Slots : inflight[i] # None ~> inflight[i] = None

----------------------------------------------------------------------------
(* Non-vacuity witnesses. Each says an interesting situation never         *)
(* happens, so TLC must report it violated; tla/tlc.sh checks that.        *)
(* W*_ names ending in "State" are invariants, the rest action properties. *)

Home(b) == \E s \in Sessions : Pref[s][1] = b

W1_DeadButSuspectState == ~\E b \in Backends : ~alive[b] /\ view[b] = "SUSPECT"
\* A 2xx sampled before a crash is delivered after it.
W2_StaleProbeOK     == [][~\E b \in Backends : probeOK[b] /\ ~probeOK'[b] /\ ~alive[b]]_vars
W3_RetryDispatched  == [][~\E i \in Slots : Dispatched(i) /\ inflight'[i].att = 2]_vars
W4_RetrySucceeded   == [][~\E i \in Slots : Answered(i, "200") /\ inflight[i].att = 2]_vars
\* Crash after the request was sent: 502, not retried.
W5_CrashMidFlight   == [][~\E i \in Slots : Answered(i, "502") /\ inflight[i].ph = "broken"]_vars
\* Dispatched from a routable view, but the backend is DOWN/RECOVERING by dial time.
W6_DialAfterDownState ==
    ~\E i \in Slots : inflight[i] # None /\ inflight[i].ph = "dial"
                      /\ view[inflight[i].b] \in {"DOWN", "RECOVERING"}
\* UP -> DOWN in one step: only 3 passive failures within the window do that.
W7_PassiveDown      == [][~\E b \in Backends : view[b] = "UP" /\ view'[b] = "DOWN"]_vars
\* A straggler: a request still on a backend that is DOWN/RECOVERING; its
\* failure report would be ignored.
W8_StragglerState   ==
    ~\E i \in Slots : inflight[i] # None /\ inflight[i].ph \in {"sent", "broken"}
                      /\ view[inflight[i].b] \in {"DOWN", "RECOVERING"}
\* A session is on a backend other than its ring owner, which went DOWN.
W9_FailedOverState  == ~\E s \in Sessions : Target(s) \notin {None, Pref[s][1]}
                                             /\ view[Pref[s][1]] = "DOWN"
\* A session's owner returns to UP while the session is elsewhere.
W10_Failback        == [][~\E b \in Backends : view[b] = "RECOVERING" /\ view'[b] = "UP"
                                               /\ Home(b) /\ OtherRoutable(b)]_vars
\* No routable backend at all (every one marked DOWN): with PanicPct > 0,
\* panic routes over the admitted backends; with PanicPct = 0, Route
\* answers 503.
W11_NoBackendState  == ~\A b \in Backends : view[b] = "DOWN"
\* The single-retry limit: the retry also fails to dial, and the client gets
\* 502 while another backend is routable.
W12_SecondDialError == [][~\E i \in Slots : Answered(i, "502") /\ inflight[i].att = 2
                                            /\ inflight[i].ph = "dial"
                                            /\ OtherRoutable(inflight[i].b)]_vars
\* Panic mode: a dispatch to a backend whose view is DOWN.
W13_PanicDispatch   == [][~\E i \in Slots : Dispatched(i) /\ view[inflight'[i].b] = "DOWN"]_vars
\* The cascade fix: a dispatch to a backend marked DOWN that is alive (its
\* probes failed, it still serves). A "200 while the view is DOWN" witness
\* would not do: a straggler dispatched while UP reaches it without panic.
W14_PanicDispatchAlive ==
    [][~\E i \in Slots : Dispatched(i) /\ view[inflight'[i].b] = "DOWN" /\ alive[inflight'[i].b]]_vars
\* A re-addressed backend loses its admission (only Readdress does that).
W15_AdmissionReset  == [][~\E b \in Backends : adm[b] /\ ~adm'[b]]_vars
=============================================================================
