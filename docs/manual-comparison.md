# F11 manual single-agent comparison

## Results recorded so far

One paid factory task has a published outcome. The published record
contains no matched manual run or prospective timing.

| Run | Observed outcome | Time and spend |
| --- | --- | --- |
| Live factory run, public `percent.py` clamp | One reviewed model dispatch produced a candidate that passed independent checks. The owner separately approved that exact candidate through the authenticated socket. Temporal recorded the first-attempt handoff with zero repairs, and a fresh restore reproduced its reviewed Git bundle. | Elapsed task time and active operator time are unknown. Reported usage was 96 input and 21 output tokens, with zero cached input and reasoning tokens. The durable pre-dispatch hold was $4.617680 and remained reserved pending reconciliation. The list-price estimate was $0.000402. Actual billed cost is unknown. [Live receipt](model-gateway-fixture.md#first-live-gateway-result) |
| Credential-free delivery exercise | The verifier rejected the first synthetic proposal. One owner-authorized repair passed and yielded a verified bundle. | No paid model dispatch. Comparable task and operator times were not measured. [Delivery fixture](delivery-fixture.md#reproduce-failure-repair-and-handoff) |
| Credential-free gateway fault exercises | Synthetic rejection, outage and interrupted-stream cases exercised dispatch and retained-reservation behavior. These are transport tests with no task outcome. | No paid model dispatch. Comparable time was not measured. [Gateway fixture](model-gateway-fixture.md) |
| Earlier macOS gateway release drill | Seatbelt rejected the exact public-IP rules. The tested external route moved to a separate Linux gateway guest. | Blocked before a paid task run. No comparable time. [External transport release](model-gateway-fixture.md#prepare-a-future-external-transport-release) |
| Independent direct-provider route | Qualification remains open. No comparable task run is recorded. | Usage, billed spend and time unavailable. [Direct route qualification](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/29) |
| Manually operated single-agent comparator | No prospective comparator was run. The independent reviewer verified the factory candidate. | Acceptance, rework, usage, spend and time are unknown. |

The provider reported the model alias `gpt-6.2-sol`. The pre-dispatch hold
sets the conservative exposure bound. Billed cost per accepted outcome and
comparative time, acceptance, and spend remain unknown.

## Experimental protocol

Three matched task pairs are a suggested descriptive starting sample for this
experiment. F11 requires a small comparison with a manual baseline.

1. **Freeze tasks and conditions before starting.** Select small tasks against
   pinned public repository revisions, each with a bounded change and
   independently testable acceptance criteria. Use disposable clones.
   Exclude tasks whose solution either operator has seen. The published clamp
   exercise is already solved and is ineligible. Freeze a task manifest with
   base, instructions, allowed paths, check and review rules, model/harness
   versions, tool and context access, and ceilings for time, retries and
   spend. Record hashes for the check material and keep any evaluator-only
   tests and prospective solutions separate until both arms finish. Public
   source does not establish that a model has never seen it. Qualify the
   selected task on the actual route before entering it in the comparison.
   The fixed clamp projection currently cannot take a different task.
2. **Match the work and alternate order.** The factory uses normal admission,
   supervised execution, independent verification, owner review and verifiable
   handoff. In the manual arm, one operator drives one pinned agent session
   and takes its candidate through the same verification, review and handoff
   requirements. Use the same model and harness, equivalent available context
   and tools, and the same task-level limits. Record the requested and
   returned model identity and any alias-only observation. Use fresh checkouts
   and sessions, no cross-arm sharing of candidates, and alternate which arm
   goes first with operators who have not seen the counterpart solve the
   task. Record mismatches and report unmatched observations separately.
3. **Start both clocks prospectively.** Record installation and enrollment
   time separately. Start a monotonic elapsed clock when the operator receives
   the frozen task. Stop when the verified handoff is accepted or the run
   reaches a declared terminal outcome or its time ceiling. Log active human
   intervals for prompting, approvals, review, repairs and any cleanup
   required for handoff. Record idle machine waits in wall time. Include
   independent review minutes in total human effort for both arms, with
   overlapping intervals by the same person counted once.
4. **Keep every result.** Record one row per task and arm, including base
   and manifest digest, run order, start and stop, terminal outcome, rework
   attempts, model dispatches, elapsed and active operator/reviewer minutes,
   reported usage, billed spend, estimates, and verifier and handoff
   evidence. Keep failed, abandoned, budget-exhausted and unresolved
   runs, including partial usage and observed reasons. Record assigned
   runs blocked before start separately. Use `unknown` for missing accounting
   and distinguish a measured zero, an estimate and a reservation.

Publish accepted handoffs divided by started task runs, with assigned and
never-started counts alongside. For operator minutes and billed cost per
accepted outcome, divide the totals across **all** started runs in an arm,
including failures and rework, by that arm's accepted count. Report times
and usage per run as well. With no accepted outcomes, the per-acceptance
figures are undefined. If any included run has unknown time or billed
cost, report that aggregate as unknown and show the known portion separately.

Predeclare the comparison result rule with the task manifest. A useful first
test is whether the factory accepts at least as many matched tasks, takes
fewer active human minutes per accepted outcome, and has zero scope or
handoff violations. Report a failure of any condition, or an inconclusive
result if evidence cannot resolve it. Publish both arms even if the factory
underperforms. The current comparison stays open until eligible tasks and
both measured arms are available.
