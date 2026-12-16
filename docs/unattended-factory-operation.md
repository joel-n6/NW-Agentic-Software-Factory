# Unattended Factory Operation

[GitHub milestone](https://github.com/joel-n6/NW-Agentic-Software-Factory/milestone/3) · Next engineering priority · Planned

An owner should be able to authorize a small class of work once, submit a qualifying issue, and come back to a merged PR and a readable account of what happened. A person who wants the final say should be able to choose exactly where the run pauses.

### Delivery order

1. **Establish the boundary.** [#63](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/63) records the interventions behind [PR #62](https://github.com/joel-n6/NW-Agentic-Software-Factory/pull/62) and specifies the policy. Count human work in chat, GitHub, the console, macOS and the terminal. Report missing observations as unknown. Decide delegated review authority before enabling automatic decisions.
2. **Build two parts in parallel.** [#64](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/64) adds the Settings editor and a read-only preview. [#65](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/65) proves the service can act after a reboot with no person present. Start with a synthetic credential and a disposable Mac. Keep all external writes off during preview.
3. **Connect the existing workflow.** [#66](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/66) takes a trusted issue to a reviewed PR. [#67](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/67) verifies evidence and performs protected merge. [#68](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/68) adds exception handling and the report. Develop these independently against recorded inputs, then run together on an existing disposable repository. Compare proposed decisions with supervised outcomes before granting any automatic write.
4. **Qualify on the factory.** [#69](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/69) first exercises faults on disposable fixtures. After explicit enablement, use one real, low-risk factory issue with objective acceptance criteria. Publish the evidence before expanding eligibility. Keep downstream adoption subject to F27.

### Settings → Human involvement

Extend the release and review settings in [#8](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/8). Select installation defaults or a repository override. Start with **Supervised**, **Review before merge**, or **Scoped unattended**, then edit individual rows. Every row shows the effective choice, its source, who can respond and why a stronger rule is locked. Provide **Ask**, **Automatic** and **Block**. Disable automatic wherever it cannot be honored.

| Stage | Example scoped unattended behavior | What interrupts the run |
| --- | --- | --- |
| Intake and plan | Accept work explicitly queued by a trusted actor for an enrolled repository | Missing criteria, changed issue, unknown risk or scope expansion |
| Model use and repair | Reserve within Funding & Budget and honor the attempt limit | Unknown cost, exhausted allowance or need for a broader grant |
| Verify and hand off | Run isolated tests and retain the exact candidate | Missing required evidence, disputed result or unexpected files |
| Push, open draft, request reviews and mark ready | Reconcile each authorized transition separately | Unexpected ref, destination or permissions |
| Decide reviews and merge | Require independently verified acceptance, both Codex reviews, policy and four CI checks | Findings, stale evidence, human requirement or changed target |
| Build and attest | Allow a separately enabled verified build | Untrusted workflow or identity change |
| Release, deploy and roll back | Block by default and retain separate authority | No implicit permission from merge or build |

For example, a maintainer can automate documentation edits in a designated directory, ask before merging source changes and block workflow edits. Check the actual changed files as well as the issue. Changes to authority, signing, credentials, CI or funding need separate owner review. A public issue, model output or repository file cannot authorize execution.

Before saving, preview a real or sample issue. Show expected pauses, remaining budget, maximum new spend, allowed writes and the exact rule behind each decision. Require an authorized change under the current policy and retain a revision history. A repository can narrow an installation grant. It cannot raise the ceiling. A running job cannot use new permissions without fresh admission.

### What happens when work stops

Retry transient failures within bounds using authenticated reads and durable workflow state. Reconcile a lost response before repeating a charge, push, check or merge. If a decision is necessary, notify once and show a single console item with the reason, evidence, permitted actions and cost. Keep it visible until resolved. An expired execution grant pauses execution. Silence never approves anything.

Pause or revoke automation from Settings. Stop new side effects, reconcile in-flight operations, restore supervised behavior and preserve prior evidence. Resuming requires a fresh check of authority, revisions, budget and review state. Never discard spent funds, erase prior decisions or undo a merge automatically.

### Qualification record

Record initial setup separately. Start the unattended measurement when an eligible issue enters the queue and end after verifying the protected merge and report. Record the issue revision, policy version, PR and merge identifiers, check sources and results, tests run or skipped, cost reserved and charged, elapsed time, retries and every human action. Lead the report with failures and omissions. Link to the complete diff and CI evidence.

A clean run needs **zero** approval clicks, personal signatures, password prompts, terminal commands, copied artifacts, manual retries or background operator assistance. A human rescue fails the trial even if the PR merges. Separately prove that missing reviews, altered scope, revoked authority and depleted funds stop the run. Restart during publication and confirm one PR, one set of checks and no duplicate spend. Restore supervised mode and verify the next run pauses as configured.

### Intervention baseline and first implementation

[PR #62](https://github.com/joel-n6/NW-Agentic-Software-Factory/pull/62) merged at `508ff85` after all seven required checks passed. The owner reported a GitHub approval, signing the decisions and allowing local prompts. That gives a lower bound of three interventions. The exact number of prompts, elapsed operator time and any other manual steps are unknown. This run fails the unattended criterion.

Count each required operator action once, even if the operator only restarts stalled automation. Record the actor category, stage, time, reason and revision. Exclude initial installation and the original trusted submission. Do not infer zero from missing observations. Count separate prompts individually.

The [Settings preview](operator-console.md#human-involvement-preview) models the installation and repository preference layers only. The offline transition tests also supply synthetic submitter, path, grant, risk, funding, evidence and host facts. Unknown or mismatched authority blocks the modeled action. A changed settings revision invalidates the modeled grant. Human requirements override automatic preferences. These tests do not establish that a live caller can verify those facts.

Live delegation remains proposed under [ADR-0032](adr/0032-unattended-operation.md). Never convert a saved preview into a grant during upgrade. A live implementation needs an independently authorized enrollment, durable history, revocation before effects and separate service qualification. Existing Solo and F27 runs still require their current human decisions.
