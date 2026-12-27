# Manual single-agent comparison

This comparison is not complete and is not an alpha requirement.
[ADR-0023](adr/0023-defer-manual-comparison.md) moved it from F11 to F16. No
result here supports a claim that the factory is faster, cheaper or better
than working by hand.

[Proposed ADR-0019](adr/0019-pin-manual-comparison-inputs.md) records the
preregistration and historical compatibility decision.

The [offline repair study](repair-prompt-study.md) compares two prompts.
The [repair evidence study](repair-evidence-study.md) tests whether a
decision can use evidence from a different stage. Neither contributes
manual or factory handoffs to these results.

## Results recorded so far

Two paid factory tasks have a published outcome. One manual run was recorded
and failed. No task has a matched pair of runs.

| Run | Observed outcome | Time and spend |
| --- | --- | --- |
| Live factory run, public `percent.py` clamp | One reviewed model dispatch produced a candidate that passed independent checks. The owner separately approved that exact candidate through the authenticated socket. Temporal recorded the first-attempt handoff with zero repairs, and a fresh restore reproduced its reviewed Git bundle. | Elapsed task time and active operator time are unknown. Reported usage was 96 input and 21 output tokens, with zero cached input and reasoning tokens. The durable pre-dispatch hold was $4.617680 and remained reserved pending reconciliation. The list-price estimate was $0.000402. Actual billed cost is unknown. [Live receipt](model-gateway-fixture.md#first-live-gateway-result) |
| Live factory run, public `signed_magnitude.py` | The fourth funded attempt produced a candidate that passed the independent check, and the owner accepted it. Three earlier attempts failed on a launch-ordering defect, an unrecorded provider failure and a rejected API key. | Operator time was not measured. Reported usage was 92 input and 47 output tokens. The list-price estimate was $0.00006, and the hold was $0.577923. Billed cost is unknown. The task is now solved and is ineligible for the comparison. [Broker result](credential-broker.md#first-live-broker-result) |
| Credential-free delivery exercise | The verifier rejected the first synthetic proposal. One owner-authorized repair passed and yielded a verified bundle. | No paid model dispatch. Comparable task and operator times were not measured. [Delivery fixture](delivery-fixture.md#reproduce-failure-repair-and-handoff) |
| Credential-free gateway fault exercises | Synthetic rejection, outage and interrupted-stream cases exercised dispatch and retained-reservation behavior. These are transport tests with no task outcome. | No paid model dispatch. Comparable time was not measured. [Gateway fixture](model-gateway-fixture.md) |
| Recorder rehearsal on an already-solved public `minutes.py` task | A signed factory installation handed off a verified Git bundle after one synthetic repair. The clock started before submission and stopped after independent bundle verification and cold readback. The manual arm was unstarted. | 37.64 seconds elapsed, two synthetic dispatches, zero paid requests. Human effort and billed cost were recorded as unknown. This rehearsal is excluded from the comparison. [Signed factory build](https://github.com/joel-n6/NW-Agentic-Software-Factory/actions/runs/47027277796) |
| Earlier macOS gateway release drill | Seatbelt rejected the exact public-IP rules. The tested external route moved to a separate Linux gateway guest. | Blocked before a paid task run. No comparable time. [External transport release](model-gateway-fixture.md#prepare-a-future-external-transport-release) |
| Independent direct-provider route | Qualification remains open. No comparable task run is recorded. | Usage, billed spend and time unavailable. [Direct route qualification](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/29) |
| Manual run, synthetic `duration.py` | Failed, with 0 of 8 checks passing. The operator's prompt asked for an unrelated program. The factory arm was never started. | 139.9 seconds elapsed, including 104.5 seconds writing the prompt. One model request. Reported usage was 8,198 input and 25 output tokens through a ChatGPT login. Billed cost is unknown. [Attempts](#attempts-on-december-11-2026) |

The provider reported the model alias `gpt-6.2-sol`. The pre-dispatch hold
sets the conservative exposure bound. Billed cost per accepted outcome and
comparative time, acceptance, and spend remain unknown.

## Attempts on December 11, 2026

One operator was assigned both arms of two small synthetic tasks, with one
model request per run and no repairs. The manual arm used `gpt-6-luna` through
Codex CLI 0.175.0. The factory arm would have used the signed `bbb5363` archive.

1. **First study, stopped after one run.** The manual `duration.py` run failed
   as described above. The operator agreed to stop because a mistaken prompt
   says little about either way of working.
2. **Second study, replaced before any run.** The operator asked for the timer
   and its 15-minute limit to be removed.
3. **Third study, stopped before any run was recorded.** The operator typed a
   partial prompt and stopped the script before anything was sent to the model.
   They described the script as a bad user experience, and the owner dropped
   the comparison from the alpha.

No factory run was started and the broker was not asked to approve any spend.
The operator and the project owner are the same person. The study records are
kept privately outside this repository, so readers cannot check them
independently.

## Experimental protocol

This experiment ends at a verified Git handoff. It can tell us whether the factory saves operator time on a matched task. Measuring the effect on a service in production requires that service’s deployment and recovery records. [DORA delivery metrics and their scope](engineering.md#measuring-delivery)

Three matched task pairs are a suggested descriptive starting sample for this
experiment. F16 requires a small comparison with a manual baseline.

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

## Record a comparison

Use the research scripts from a checkout of the factory. One directory holds the assignments, clock records, and evidence for both arms. Keep it outside the repositories being compared. Use the same directory when collecting each session so the report can show which assignments never started.

Freeze the task, checks, comparison rules and planned arm order before revealing the task. Create a self-contained Git bundle from the reviewed public fixture using `git bundle create /absolute/path/to/base.bundle HEAD`. Record its full commit ID as `base_revision` and its SHA-256 as `base_bundle_sha256` in the reviewed manifest. Keep the reviewed bundle with the evaluator's retained inputs. At review, save the manifest's SHA-256 independently as `reviewed_manifest_sha256`; do not recalculate it from a changed source at freeze time. Keep the source manifest and study outside those checkouts in a private persistent directory. The example assigns one task to both arms. Add another `--task` argument for each additional task.

```sh
umask 077
study="$private_research_dir/f11-comparison"
base=$(git -C "$disposable_repo" rev-parse --verify 'HEAD^{commit}')
python3 -I scripts/comparison_clock.py freeze "$study" \
  --task sample "$base" "$frozen_manifest" "$reviewed_manifest_sha256" manual
```

The command checks that the reviewed manifest names the assigned base and pins a bundle digest. Freeze then creates a new study directory, copies the reviewed manifest bytes and prints the SHA-256 of `study.json`. If an interrupted freeze did not return a digest, retry with the identical inputs. The command resumes only if the published files match those inputs. It reports a conflict if the path contains different or unreadable data. Save the returned digest outside the study directory at preregistration. Set `study_sha256` from this independent record when recording or reporting. Both commands require the original digest and verify every retained task manifest against it. The report can read historical version 1 studies with their original evidence scope. Supply a retained digest when one exists or use `--allow-unpinned-legacy` for a historical report. The recorder requires a pinned version 2 study. The report exposes `study_version`. A `study_pin` of `verified` means the report verified a version 2 preregistration pin and the retained manifests. `legacy_file_digest_verified` confirms only the historical study file. Keep evaluator-only materials separate from the inputs given to operators. Run the clock on an awake host and use a separate terminal for the work itself. Run the recorder with the assigned task ID and arm.

For each arm, use the same retained bundle and preregistration digest to
create an independent checkout in an evaluator-controlled staging directory.
Use the same platform and Git version for both arms. The command prints
the checkout path and saves the verified manifest in its parent directory.

```sh
arm_repo=$(python3 -I scripts/comparison_clock.py stage "$study" sample \
  "$base_bundle" "$private_research_dir" --study-sha256 "$study_sha256")
```

Staging verifies a private copy of the bundle before Git reads it. It imports
the pack into fresh Git metadata and checks out the full assigned commit. The disposable
fixture profile accepts reviewed bundles up to 64 MiB. Before invoking Git,
staging checks the full pack for at most 4,096 objects and 192 MiB in total
expanded history, including reconstructed delta sizes, with a 128 MiB cap
per object. Staging rejects bundle filters and prerequisites and runs the
same strict Git pack import as [factory candidate preparation](candidate-worktree.md).
It verifies that the imported objects match the pinned commit's reachable history.
It applies the factory's 2 MiB file listing and 64 MiB raw checkout limits.
The full tree listing is limited to 8 MiB and 4,096 entries, including
directories. The materialized checkout is limited to 128 MiB, including
an allowance for paths marked for CRLF conversion.
Use reviewed fixtures without symlinks, submodules, or declarations of Git
filters, ident, or working-tree encoding. Git runs with private scratch, a wall-clock
deadline, CPU and per-file limits, and a bounded delta cache. Linux also
enforces a process address-space limit. A staging supervisor retains its
original process-group identity until Git and its helpers are accounted for.
Each staged repository defaults to LF
and honors explicit tracked EOL attributes. Use the exact `.gitattributes`
spelling for these regular files. Before checkout, staging checks for
directory and filename aliases on the actual volume, including collisions
with Git metadata. It allows at most 64 KiB of tracked `.gitattributes`
content across all directories before Git parses the rules. It reads
attributes from a temporary index of the pinned commit and rejects a scan
that emits diagnostics or exceeds
32 MiB or 1,024 attributes per path. It then checks that the expected
paths have at most 24 components, resolve to distinct filesystem entries,
and preserve tracked executable bits on the staging volume.
Run staging as the evaluator on disposable, size-limited storage outside
both agents' execution environments. Keep that storage dedicated to the
study and supervise staging through cleanup before reusing it.
Choose the visibility boundary before staging either arm. Use separate
disposable guests or separate OS accounts with isolated input permissions.
Two private directories owned by a shared agent account do not isolate
the arms. Keep study logs, evaluator-only tests and the other arm's work
outside both agents' mounts and filesystem permissions.

- For a file-only factory route, keep the complete Git checkouts
  evaluator-only. Give the manual agent the equivalent approved files and
  instructions in a clean input directory with no repository metadata.
  Disable repository and network discovery for both arms. Verify that
  neither agent can read Git configuration, refs, history, other source
  files, or evaluator-only material. After the run the evaluator imports
  the permitted output into the retained checkout for verification and
  handoff.
- Mount an assigned checkout only when both harnesses are meant to expose
  a repository. Verify that both see the same pinned Git history and same
  approved inputs, and that neither can read the peer, evaluator logs, or
  anything else outside its assigned scope.

Record the execution identities and probe each boundary before dispatch.
Keep the isolation observations with the study checkpoints. Hold the
comparison if either isolation check fails.

Before either operator sees the task, the evaluator must verify every check or
other input referenced by the retained manifest against its recorded SHA-256
and stage those verified bytes for that arm. Keep evaluator-only tests separate
until both arms finish. Record the actual base and staged input hashes with the
arm's evidence. Compare path, mode and content SHA-256 for every tracked file
readable by either agent in the actual worktrees, including read-only context.
Retain the inventory with the arm evidence. Require both inventories to
match, with each edited file also matching the reviewed preimage. If both
harnesses expose only explicitly approved inputs, verify that restriction and
compare the paths and hashes of those inputs. For a factory public-file task,
compare the factory preparation receipt's preimage digest with a hash taken
directly from the manual arm's staged file and record any other visible inputs.
Git attributes can produce
different worktree bytes for the same commit, so a matching commit ID alone
does not establish equivalent input. For both arms, disable system Git
attributes for all Git operations with `GIT_ATTR_NOSYSTEM=1`, or verify that
the Git binary in the pinned environment has no system attributes file or
that the file is empty and cannot be changed by the harness. The latter is
the check for factory launch profiles that construct their own environment.
Record the Git identity and the chosen check with the input hashes. Use
the pinned environment's clean Git configuration for both arms. If the
conditions cannot be verified or the bytes differ, hold the pair. Record a
blocked arm if a referenced input cannot be verified. Retain the frozen inputs
and record the reason for the block.

```sh
python3 scripts/comparison_clock.py record "$study" sample manual --study-sha256 "$study_sha256"
```

Enter `start` when the operator receives the task. Mark work as it happens with `begin PERSON ACTIVITY` and `end PERSON ACTIVITY`. For example, `begin p1 review` and `end p1 review` record a review interval for one person. Use the same pseudonym for their prompting, review and repair work in that arm. The report counts concurrent activities by one person once and adds the time contributed by separate people. Time spent waiting for a model contributes to elapsed time.

At the endpoint, enter `finish accepted complete` if the handoff was accepted and all human intervals were recorded. An observed failure can end with `finish failed complete`. Use `unknown` instead of `complete` when someone’s time was missed or a scripted rehearsal had no human observer. Other terminal outcomes are `abandoned`, `budget_exhausted`, and `unresolved`. Enter `blocked` for an assigned run that could not start. An interrupted recorder leaves its observations available for inspection. Keep that record. A fresh attempt requires its own preregistered assignment.

Collect the other arm with the same command, replacing the `manual` positional argument with `factory` while keeping `--study-sha256 "$study_sha256"` unchanged. Independently verify each accepted candidate and handoff using the frozen checks. Keep a verification receipt and a handoff receipt that identify the exact candidate and bundle. Each receipt can contain up to 64 KiB. Store a larger Git bundle separately and include its digest in the handoff receipt. Copy their bytes into the study under `sample.manual.verification` and `sample.manual.handoff` for this example. Add their SHA-256 values and any measured accounting in `sample.manual.observations.json`. Use the corresponding arm name for each run.

```sh
python3 - "$study" "$study_sha256" <<'PY'
import hashlib
import json
from pathlib import Path
import sys

directory = Path(sys.argv[1])
def digest(name):
    return hashlib.sha256((directory / name).read_bytes()).hexdigest()

observed = {
    "study_sha256": sys.argv[2],
    "task": "sample",
    "arm": "manual",
    "verification_sha256": digest("sample.manual.verification"),
    "handoff_sha256": digest("sample.manual.handoff"),
}
(directory / "sample.manual.observations.json").write_text(json.dumps(observed) + "\n")
PY
python3 scripts/comparison_report.py "$study" --study-sha256 "$study_sha256"
```

The report checks the two receipt digests for each claimed acceptance. The independent reviewer establishes what the receipt proves. Keep the original task, model and harness identities, check results, run IDs, and provider usage records with the study. Optional numeric observations are `dispatches`, `repairs`, `input_tokens`, `output_tokens`, `billed_microusd`, `estimated_microusd`, and `reserved_microusd`. A micro-USD is one millionth of a US dollar. Enter zero only when the source establishes zero. Omit an unknown value. When billing settles, update the observations from the invoice and regenerate the report.

Each task’s pairing status shows whether both arms reached a recorded endpoint. The report flags incomplete pairs, uncertain acceptances and deviations from the planned order. Read elapsed seconds and person-minutes per accepted handoff alongside the per-arm counts.

A timer records the interval between operator declarations. The researcher is responsible for the accuracy of the human intervals and for matching conditions between arms. Use the frozen decision rule to interpret the per-arm results.

### Read an archived comparison

Run from the project root. Use a digest retained independently at freeze time.
Never regenerate it from the archive to claim independent verification.

```sh
# Version 1 with a retained digest, or current version 2
python3 scripts/comparison_report.py "$study" --study-sha256 "$study_sha256"
# Version 1 without a retained digest
python3 scripts/comparison_report.py "$study" --allow-unpinned-legacy
# Earlier version 2 with a missing bundle pin
python3 scripts/comparison_report.py "$study" --historical-v2 --study-sha256 "$study_sha256"
# Earlier version 2 only when no independent digest survives
python3 scripts/comparison_report.py "$study" --historical-v2
```

Historical v2 reports mark `historical_v2` true. Each manifest must match its
assigned SHA-256, full base revision and any planned order. Each task shows
whether a bundle pin is present or unavailable. Reporting does not verify the
bundle bytes. With `study_pin` set to `not_supplied`, the files demonstrate only
internal consistency. Exclude these historical runs from fully pinned results.
The reporting option never rewrites records or changes freeze, staging or
recording requirements.
