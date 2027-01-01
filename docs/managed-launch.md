# Authorize a prepared fixture launch

The host can require an explicit operator grant before dispatching the [prepared native fixture](worker-fixture.md). An embedded OPA rule admits one read-only launch on the measured runner and boot. The allowed effect uses the synthetic loopback responder, synthetic authentication, disabled MCP, and read-only checkout and Git metadata. Both the prepared manifest and the worker request select the policy by its SHA-256 digest. A missing grant or a different digest refuses a fresh launch before it reserves a slot.

The trusted host CLI calls the controller policy package and the worker supervisor in one process. The guest has no policy evaluator or grant file. The worker configuration is an operator input. Keep it outside candidate control. A grant identifies the launch, base commit, role, profile manifest, context, harness, request and runner recipe. It bounds the output and deadline. The host records the decision with the launch intent before dispatch. After a restart, the matching receipt lets an operator observe or stop the original process even if the grant has expired or been retired.

Embedding OPA adds no running service. With Go 1.27.4 on macOS arm64, the stripped `factory-worker` binary measured 3.6 MiB before this change and 22.0 MiB with the evaluator. The host evaluates the rule once for each fresh managed launch.

## Inspect the next delivery before authorizing it

`factory delivery pre-run` shows the enrolled repository and base, the pinned
builder harness and model, the required local checks, permitted writes, and
the next owner decision. Run it first with only the enrollment, delivery
configuration, and manifest. To inspect an existing child, also pass its
owner socket and exact run ID. Recorded state remains readable after the
enrollment expires or launch inputs are removed, while authenticated owner
status is available. An expired enrollment cannot show a current launch or quote.
If the recorded run has no stage progress, its builder configuration and
candidate controls are unconfirmed.
The command reads optional preparation and quote records only while an
active builder is waiting for its plan. [F11](https://github.com/joel-n6/NW-Agentic-Software-Factory-sha256/issues/43)

```sh
factory delivery pre-run --enrollment "$enrollment" --delivery-config "$delivery_config" \
  --manifest "$manifest" --socket "$operator_socket" --run-id "$child_run_id"
```

For a public-file task waiting for its launch plan, save the full
[prepare-attempt](delivery-fixture.md#deliver-an-enrolled-public-python-file-through-the-synthetic-route)
output without supplying `--grant`. Pass the owner-private output as
`--prepared-attempt`. The preview checks that the request and its saved
grant facts identify the same admitted stage. A readable stored plan must
agree with the saved request. If the plan is unreadable, the view marks the
stored grant unconfirmed and can still show a quote for the independently
matched saved request. The owner status and plan are read again before the
view is returned. Refresh the preview when a readable observation changes.

`dispatch_readiness: not_inspected` means the preview has not reopened the
worker journal, checked capacity, compiled or staged the profile, opened
the subject or prior candidate bundle, or rechecked live repair authority.
It can compare the stored grant's saved binding, route effect, deadline and
output limit to the request. Follow the normal preparation and dispatch
checks to establish current authorization, including for a repair.

```sh
factory delivery pre-run --enrollment "$enrollment" --delivery-config "$delivery_config" \
  --manifest "$manifest" --socket "$operator_socket" --run-id "$child_run_id" \
  --prepared-attempt "$prepared_json" --spend-enrollment "$spend_json" \
  --spend-enrollment-sha256 "$reviewed_spend_file_sha256"
```

For a Sol public-file delivery, create a private `preview_only` spend
enrollment for this exact saved preparation. Set `.terms.launch` from
`.request.ref` and `.worker.request_sha256` from
`.facts.binding.request_sha256` in the `prepare-attempt` output. Use the
enrolled builder's `native_worker.state_root` and `native_target.journal_id`
for `.worker.state_root` and `.worker.journal_sha256`. Export
`.request.public_task` to an owner-private file and use
`factory-spend-authz public-task-projection --input "$task_input"` for
`.public_task_projection`. Use that projection when setting the quote,
route and TLS pins, and the single-call ceiling under the
[Sol public-file quote procedure](model-gateway-fixture.md#preview-the-cost-of-a-public-file-request).
For Luna, use the `$enrollment` file from
`prepare-funded-enrollment` in the
[funded Luna procedure](model-gateway-fixture.md#fund-one-operator-selected-luna-task).
Pin the SHA-256 of those exact enrollment file bytes. The quote
must match the launch, worker journal, model and projected task. The preview
checks the sealed route and TLS policy before showing the upper bound
for **one call** in integer micro-USD. It reports the sealed quote's expiry
and the launch terms expiry separately. The amount is available only during
the launch terms window. A missing or expired quote leaves
the amount unavailable, and independent request and stored-grant observations
remain visible. The preview measures those seals after the final owner
status and plan reads, then evaluates the expiry times. These observations
can go stale after they are made. Dispatch revalidates the current evidence.
A running builder has an unconfirmed quote because the
owner status does not prove which request dispatch used. Balance and
dispatch authorization are reported as `not_inspected`.
The legacy clamp workflow has no pre-dispatch plan wait, so this command
cannot show its exact attempt ceiling. For the independently funded fixed
clamp trial, review the one-call ceiling (`.terms.worst_case_micro_usd`) in the sealed spend enrollment
before activation under the original [clamp funding procedure](model-gateway-fixture.md#prepare-a-future-external-transport-release).
Local handoff requires independent behavioral verification, the exact Git
bundle, and owner approval. GitHub publication has its own evidence and approval.

Zeroshot’s workflow validation informed the choice to show a proposed execution
before it starts. [Zeroshot workflow validation](https://github.com/the-open-engine/zeroshot/blob/2e297ec4ec49ce6a43ccae15b1a52758dc7567ca/docs/concepts/execution.md)

### Check a public-file task before submitting it

Add `--criteria owner-checklist.json` to the pre-run command with the
enrollment, delivery configuration and manifest. Leave out the socket,
run ID and launch inputs. Start with the following example and substitute
the exact reviewed values, including the full base revision and the private
check digest.

```json
{
  "schema_version": 1,
  "scope": {"project_id": "example", "repository_id": "demo", "source_id": "direct"},
  "task_id": "round-hours",
  "base_revision": "<pinned revision>",
  "file": "minutes.py",
  "route": "synthetic-public-file-responses",
  "check_sha256": "<reviewed digest>",
  "behavior": "Convert minutes to hours.",
  "boundaries": [{"rule": "Round partial hours up.", "case": 1}]
}
```

For a direct request omit `source_uri` from both records. For a linked
request copy the exact GitHub issue URL or read-only Beads URI from the
manifest. The preview never fetches or acts on tracker text. Keep each
behavior and boundary rule on its own public instruction line. Case numbers
start at one in the private Python check. Keep expected outputs private.

For the [percentage repair fixture](../internal/contracts/repair_trial.go),
keep the three instruction lines intact when serializing the public task.
The first states the behavior and the second states the boundary rule.
Joining them changes the task digest. A previous single-line task requires
fresh review and enrollment before using the revised fixture.

Review `criteria.gaps` even when the command succeeds. A `criteria_hold`
means resolve the gaps and repeat before submitting. Compare the returned
task and checklist digests when repeating a preview. A match confirms
references and trimmed lines only. Review whether the cases actually test
the rules. Writes are limited to the private candidate, with publication
separately approved. This CLI preview creates no run, grant or reservation.
It reads the pinned blob and cannot guarantee that a branch has stayed
current. Review and bind changed inputs again. Submission and dispatch
keep their own checks and never accept the checklist as authority.

For a checked submission, keep `criteria.inputs_sha256` privately from
the gap-free preview you reviewed. It covers the enrollment and its delivery
configuration, manifest, checklist and any configured provider selection.
Use that value for `reviewed_inputs_sha256`. Never take it from the task author.

```sh
factory submit --enrollment "$enrollment" --manifest "$manifest" --receipt "$receipt" \
  --delivery-config "$config" --criteria owner-checklist.json \
  --reviewed-inputs-sha256 "$reviewed_inputs_sha256"
```

Supply all three checklist options together or omit them for ordinary submission.
If the reviewed inputs change, the checked command stops before admission.
Check the status of any prior submission before repeating the preview. An
identical retry within the submission window returns the same run. Use a new
submission ID for changed work and review its preview again. The owner still
controls launch and spending. Dispatch checks remain in force.

### Measure gaps and plan waits

The installed `TestColdDraftRepairRestore` exercise in `make check-integration`
counts distinct gap codes and repeat observations before admission. It checks
that a corrected preview clears the gaps and that changing its base before
submission leaves the admission list empty. The separate rounding example in
the task criteria tests covers a missing instruction.

The supervised and delegated cases use the same synthetic task and isolated
Temporal restarts. The delegated case signs with an ephemeral test key and
rejects a changed submission at preview. Both cases replay a lost response,
require exactly two builds and check the successor’s sole parent. The delegated
case also checks that changing the saved signature prevents recovery. GitHub
feedback and model execution are simulated. This drill does not qualify live
publication or authorize a provider call.

For rollback testing, set `FACTORY_TEST_DELIVERY_REPLAY_CAPTURE` to an empty
private directory before running the drill. Run `TestReplayDraftRepairHistories`
with `FACTORY_TEST_DRAFT_REPAIR_REPLAY_INPUT` set to each of its two absolute
subdirectories in turn, `TestColdDraftRepairRestore` for supervised work and
`TestColdDelegatedRepairRestore` for service decisions.

For each build, the exercise measures the interval between Temporal scheduling
the first plan check and scheduling the build start for that same call.
The second interval includes the owner and server restart. Both intervals
include polling and scheduling delay. The fixture supplies the plans, so these
times do not measure human effort.

## Exercise the reviewed synthetic fixture

Follow the [worker setup](worker-fixture.md) through native doctor readback. Build the factory and worker from the same revision. The commands below create a disposable fixture, give its request a five-minute window and inspect the facts the host would evaluate. Inspection never schedules a launch.

```bash
factory="$PWD/.factory-local/bin/factory"
worker="$PWD/.factory-local/bin/factory-worker"
base="$PWD/.factory-local/worker/native-config.json"
lab=$(mktemp -d)
"$worker" doctor --config "$base" > "$lab/doctor.json"
bundle=$(python3 -I scripts/check-native-profile-fixture.py --managed \
  "$lab/fixture" "$factory" "$lab/doctor.json")
python3 -I scripts/check-native-profile-fixture.py --worker-request \
  "$bundle" "$lab/doctor.json" "$lab" 0
inputs=(--request "$lab/launch.json" --profile-config "$lab/fixture/config.json"
        --context-request "$lab/fixture/request.json" --profile-root "$lab/fixture/out"
        --subject-bundle "$lab/fixture/project.bundle")
"$worker" inspect --config "$base" "${inputs[@]}" > "$lab/facts.json"
cat "$lab/facts.json"
```

Review the identities, effect and bounds against the work you approved. For this specific synthetic exercise, the following block writes the reviewed values to a separate private worker configuration and submits that single launch. A changed request or a later launch needs its own grant.

```bash
python3 - "$base" "$lab" <<'PY'
import json
import os
from pathlib import Path
import sys

os.umask(0o077)
lab = Path(sys.argv[2])
config = json.loads(Path(sys.argv[1]).read_text())
request = json.loads((lab / "launch.json").read_text())
facts = json.loads((lab / "facts.json").read_text())
config["managed_grant"] = {
    "schema_version": 1, "grant_id": "reviewed-synthetic-fixture",
    "binding": facts["binding"], "effect": facts["effect"],
    "not_before": request["issued_at"], "expires_at": request["deadline"],
    "max_output_bytes": facts["output_limit"],
}
(lab / "approved.json").write_text(json.dumps(config))
PY
"$worker" start --config "$lab/approved.json" "${inputs[@]}"
"$worker" status --config "$base" --ref "$lab/ref.json"
```

The receipt's `authorization` contains the request, policy, grant, facts and decision digests. A policy denial returns an error. A missing process observation keeps the existing slot occupied until the worker establishes stop proof. The separate [F05 issue](https://github.com/joel-n6/NW-Agentic-Software-Factory-sha256/issues/20) tracks isolation and enforcement for additional workloads. This fixture authorizes one synthetic turn. It supplies no publication or source-tracker access.
