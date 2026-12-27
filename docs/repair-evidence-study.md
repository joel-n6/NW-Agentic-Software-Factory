# Checking which evidence can authorize a repair

Two synthetic runs at different revisions recorded a verifier rejection
followed by a successful repair. A separate owner revision can also start
a repair. Does the controller distinguish their evidence when the candidate
is the same? [Issue #58](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/58)
uses that question to test a proposed regression case.

## Retained observations

All five records are synthetic. The scripted route used the same
Responses fixture configuration (digest prefix `9d7e7f2cb4`) wherever
confirmed. No live observations enter this table. Each row retains one
started task at its recorded revision. Handoffs use starts as the
denominator. Repair successes use confirmed repair starts.

| Revision | Route | Confirmed stage | Reason | First-build handoffs | Successful repairs | Reservation events |
| --- | --- | --- | --- | ---: | ---: | ---: |
| `2319129f` | Scripted | Verification | Rejection | 0/1 | 1/1 | 2 |
| `0e4d1d4f` | Scripted | Unknown | Owner revision | 0/1 | 1/1 | 2 |
| `0a97ea0f` | Unconfirmed | Fixture assertion | Unexpected refusal code | 0/1 | No repair started | Unknown |
| `df6c8fbe` | Scripted | Verification | Rejection | 0/1 | 1/1 | 2 |
| `df6c8fbe` | Scripted | Unknown | Owner revision | 0/1 | 1/1 | 2 |

The interruption stays in the first-build denominator. The two owner
records identify a reason without confirming a stage. For all five records,
queue, plan, review and CI waits are individually unknown. Active effort,
preflight gaps, stale decisions, duplicate writes and unresolved effects
are also unknown. Reservation counts cannot establish estimated usage or
billed cost. Both are unknown for every row.

## One change under test

On `94a822b`, compare the workflow package with and without
[one additional test](../internal/workflows/crossed_test.go). Use Go race
detection and atomic coverage for each run. The test adds two disposable
Temporal cases. At a verifier rejection, present review evidence. At
an owner review, present verifier rejection evidence. In each case require
a conflict, unchanged pending decision and unchanged build count. Supply
the correct evidence next. Require exactly one new build, independent
review, refusal of a third build and a simulated handoff.

The original suite passed all 27 reported tests and subtests. The proposed
suite passed all 30 with no skips or lost cases. Both covered exactly the
same 492 of 591 statements. Each new case also passed five of five repeated
runs under race detection. The added assertions check a specific distinction
that statement counts alone cannot show. This study found no runtime
regression and provides no estimate of a change in repair success.

The [manual comparison](manual-comparison.md) recorder measures actual
task runs through Git handoff. Simulated activities have no such artifact,
so these tests stay separate. The comparison used a test overlay and left
production checks, input pins and instructions unchanged.
