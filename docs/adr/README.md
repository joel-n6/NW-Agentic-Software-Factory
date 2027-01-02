# Architecture decision records

Record decisions that would be expensive or risky to reverse: task ownership, persistence, authority, workflow contracts, integration boundaries, and required dependencies. Capture context, alternatives, consequences, evidence, and conditions for revisiting the choice. Routine code edits need no ADR.

Create the next numbered file from [the template](template.md) and add it to the index below. Status is **Proposed**, **Accepted**, **Rejected**, or **Superseded**. A maintainer accepts a proposed decision through review and records the decision authority. Agent capability or a passing test cannot promote a proposal. ADR-0010 records the maintainer-delegated architecture finalization. Accepted records select the implementation direction; their runtime qualifications are still pending.

Accepted means the project has chosen a direction, not that the implementation exists or has passed qualification. Keep implementation and qualification evidence separately linked to the relevant issue/release. Preserve accepted rationale; a material replacement gets a new ADR and a reciprocal supersession link. Update the architecture, plan, tests, and index affected by a decision in the same change. The documentation checker validates record identity, status, required sections, and index coverage; humans review the merits and authority evidence.

| Record | Status | Decision |
| --- | --- | --- |
| [0001](0001-standalone-development-factory.md) | Accepted | Standalone software development factory |
| [0002](0002-durable-orchestration.md) | Accepted | Go controller with Temporal orchestration |
| [0003](0003-task-and-integration-ownership.md) | Accepted | Task authority and optional integration boundaries |
| [0004](0004-worker-and-publication-boundaries.md) | Accepted | Interchangeable workers and separate publication authority |
| [0005](0005-repository-boundaries.md) | Accepted | One module with enforceable package boundaries |
| [0006](0006-apache-2-license.md) | Accepted | Apache-2.0 project license |
| [0007](0007-independent-gateways.md) | Accepted | Separate managed model and MCP gateway profiles |
| [0008](0008-versioned-harness-profiles.md) | Accepted | Versioned harness profiles and two skill scopes |
| [0009](0009-isolated-repositories-and-factory-first.md) | Accepted | Isolated repositories and factory-first adoption order |
| [0010](0010-lean-release-and-community-planning.md) | Accepted | Bounded alpha, independent extensions and GitHub community planning |
| [0011](0011-gateway-first-live-qualification.md) | Accepted | Gateway-first live qualification and independent direct access |
| [0012](0012-installation-writable-repository-ownership.md) | Accepted | Installation-wide writable repository ownership |
| [0013](0013-post-draft-continuation.md) | Accepted | One owner-authorized repair after draft feedback |
| [0014](0014-installed-release-generations.md) | Proposed | Single-host release activation and rollback |
| [0015](0015-fund-one-public-task.md) | Proposed | One operator-funded public task on the single-host gateway |
| [0016](0016-reserve-one-draft-attempt.md) | Accepted | Durable reservation for one staged draft creation attempt |
| [0017](0017-reserve-one-candidate-branch-push.md) | Proposed | Create one new branch from a verified Git bundle |
| [0018](0018-unattended-provider-broker.md) | Proposed | Application-specific credential custody and unattended, preapproved spend |
| [0019](0019-pin-manual-comparison-inputs.md) | Proposed | Pin inputs and evidence for prospective manual comparisons |
| [0020](0020-retire-disposable-publication-trial.md) | Accepted | Retire a disposable publication trial after journal loss |
| [0021](0021-trusted-release-verifier.md) | Accepted | Trusted native GitHub CLI for manual release verification |
| [0022](0022-local-operator-console.md) | Proposed | Optional local browser console and owner settings |
| [0023](0023-defer-manual-comparison.md) | Accepted | Release the alpha without a manual-work comparison |
| [0024](0024-stable-broker-identity.md) | Accepted | Stable macOS broker directory identity |
| [0025](0025-scoped-funding.md) | Proposed | Scoped budgets for metered provider work |
| [0026](0026-hosted-review-evidence.md) | Proposed | Verify hosted Codex Security receipts for signed decisions |
| [0027](0027-signed-in-review-reads.md) | Proposed | Opt into signed-in GitHub CLI reads for review decisions |
| [0028](0028-apfs-repository-identity.md) | Proposed | Preserve Git directory identity across APFS remounts |
| [0029](0029-legacy-broker-remount.md) | Proposed | Reconcile an independently documented legacy broker remount |
| [0030](0030-solo-maintainer.md) | Accepted | Solo maintainer review for a repository with one eligible human |
| [0031](0031-broker-identity.md) | Proposed | Opt-in broker identity migration |
| [0032](0032-unattended-operation.md) | Accepted | Delegate narrowly scoped unattended decisions |
| [0033](0033-prelogin-app-enrollment.md) | Accepted | Require separate pre-login GitHub identities |
| [0034](0034-local-test-proposals.md) | Proposed | Qualify local Python test proposals before delegation |
| [0035](0035-exception-control.md) | Accepted | Resolve unattended exceptions from the local console |
| [0036](0036-delegated-draft-repair.md) | Accepted | Preauthorize one correction to a published draft |
| [0037](0037-behavioral-verification.md) | Accepted | Verify observable behavior and curate scoped engineering lessons |
| [0038](0038-service-handoff.md) | Accepted | Attribute delegated local handoffs to the review service |
| [0039](0039-service-identity.md) | Accepted | Keep separate Developer ID identities for unattended macOS roles |
| [0040](0040-subscription-journey-trial.md) | Proposed | Delegate one subscription-generated journey regression |
