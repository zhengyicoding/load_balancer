--------------------------- MODULE MCLoadBalancer ---------------------------
(***************************************************************************)
(* TLC model: 3 backends, 3 sessions (safety); liveness on smaller models  *)
(* (below). Pref is                                                         *)
(* each session's ring order                                               *)
(* (owners clockwise from its key). s1 and s2 share an owner but fail over *)
(* to different backends, as keys on different vnodes of one owner do.     *)
(***************************************************************************)
EXTENDS LoadBalancer

CONSTANTS b1, b2, b3, s1, s2, s3

MCBackends == {b1, b2, b3}
MCSessions == {s1, s2, s3}
MCPref     == (s1 :> <<b1, b2, b3>>) @@ (s2 :> <<b1, b3, b2>>) @@ (s3 :> <<b2, b3, b1>>)

\* Liveness models (M8.5; docs/ARCHITECTURE.md "TLA+ model (M7)" has why
\* they are enough):
\*   LoadBalancerLivenessCrash.cfg     CrashDetected: 1 backend, no requests
\*   LoadBalancerLivenessRequests.cfg  RequestsAnswered: 2 backends x 1 session
MCBackends1 == {b1}
MCSessions0 == {}
MCPref0     == [s \in MCSessions0 |-> <<>>]
MCBackends2 == {b1, b2}
MCSessions1 == {s1}
MCPref2     == s1 :> <<b1, b2>>
=============================================================================
