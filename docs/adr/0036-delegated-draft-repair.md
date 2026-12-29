# ADR-0036: Preauthorize one correction to a published draft

Status: Accepted
Date: 2026-12-28
Decision authority: Maintainer approval on 2026-12-28 for [#66](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/66). Each run still requires explicit opt-in.

## Context

[Issue #66](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/66) calls for one bounded repair without manual transitions on the eligible path. A failed generation can already consume the second attempt before any PR exists. [ADR-0013](0013-post-draft-continuation.md) requires an owner correction to repair a published draft. The [operator path](../../internal/control/post_draft_repair.go) records that person's identity. [ADR-0032](0032-unattended-operation.md) permits separate machine decisions on low-risk work. The [current trial grant](../../internal/providerconfig/acceptance.go) does not bind a correction to a specific failure.

## Decision

For an eligible low-risk task, let the owner opt in at submission by pairing one approved correction with one required CI check and its GitHub App ID. Keep the supervised path unchanged. Existing grants and the Automatic preference alone confer no repair authority.

1. Bind the correction digest, check identity and original two-attempt ceiling to the versioned run grant. Retain the exact approved text privately. Keep the original repository, base, issue criteria, files, provider, expiry and funding limits. Require separate authority to update the same draft branch.
2. Have the independent reader confirm a single completed failure from that producer on the exact first handoff and current draft head. Bind the PR, check run, original evidence and grant revision to a service decision. Never put raw CI output or PR comments in the prompt. Hold on ambiguous retries, cancellations, reviewer objections, security findings or changed scope.
3. Reserve the sole remaining attempt in the original durable workflow. Use one reservation per original run across supervised and delegated requests. Return the existing child on identical replay and hold on conflicting input. A prior generation retry leaves no attempt. Carry forward uncertain charges and enforce all three funding ceilings before dispatch.
4. Record the service identity separately from any owner identity. Recheck revocation, expiry, policy and refs before each effect. Verify the successor against the original base and require the old head as its sole parent. Update only the same PR by a fast-forward conditional on that old head. Reconcile an uncertain write before retrying. Never create a replacement PR automatically.
5. Require new verification, independent acceptance, both Codex reviews and all seven checks for the new head. Preserve mandatory human gates. A second failure ends automation and produces one actionable hold.

## Alternatives

Keeping every correction supervised preserves the existing workflow but interrupts the eligible run. Giving the model raw feedback and discretion to choose its own repair would let untrusted text expand the task. A fixed correction limits the pilot to predictable failures.

## Consequences

Owners must anticipate one recoverable failure. A check name can cover several causes, so start with a dedicated fixture check for a single condition. Roll back by disabling new delegated admissions and reconciling in-flight reservations and writes. Preserve prior service evidence and never translate it into an owner approval.

## Evidence and revisit conditions

Before live enrollment, extend the [repair tests](../../internal/workflows/draft_repair_test.go) and [restore drill](../../test/integration/post_draft_repair_test.go). Exercise competing requests, stale feedback, exhausted budget, restart after reservation, lost push response, revocation and repeated failure. Compare supervised and delegated runs on equivalent fixtures. Require one PR, at most two attempts, no duplicate charge or write, and fresh evidence on the corrected head. Revisit the scope only after [#69](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/69) records intervention counts. Acceptance of this decision grants no live authority.
