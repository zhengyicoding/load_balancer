--------------------------- MODULE MCLoadBalancer ---------------------------
(***************************************************************************)
(* TLC model: 3 backends, 3 sessions (safety), 3 x 1 (liveness). Pref is   *)
(* each session's ring order                                               *)
(* (owners clockwise from its key). s1 and s2 share an owner but fail over *)
(* to different backends, as keys on different vnodes of one owner do.     *)
(***************************************************************************)
EXTENDS LoadBalancer

CONSTANTS b1, b2, b3, s1, s2, s3

MCBackends == {b1, b2, b3}
MCSessions == {s1, s2, s3}
MCPref     == (s1 :> <<b1, b2, b3>>) @@ (s2 :> <<b1, b3, b2>>) @@ (s3 :> <<b2, b3, b1>>)

\* Liveness model (LoadBalancerLiveness.cfg): 3 backends, 1 session. See
\* docs/ARCHITECTURE.md "TLA+ model (M7)" for why that is enough.
MCSessions1 == {s1}
MCPref1     == s1 :> <<b1, b2, b3>>
=============================================================================
