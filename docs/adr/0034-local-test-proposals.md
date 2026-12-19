# ADR-0034: Qualify local Python test proposals before delegation

Status: Proposed
Date: 2026-12-18
Decision authority: Pending maintainer review

## Context

[Unattended operation](0032-unattended-operation.md) currently handles a fixed documentation task. [Issue 40](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/40) needs a real test. Returning an entire tracked file exceeds the output allowance of the first supervised coding route. Expanding a Markdown grant to arbitrary source changes would invalidate its acceptance evidence.

## Decision

Experiment with a pinned Codex CLI using ChatGPT sign-in returning only a Python test body. Bind the public issue bytes and tracked preimage before inference. Use a fixed fixture, a small syntax subset, a disposable networkless verifier, and at most one repair. Check unchanged source, observe actual transitions and challenge the test with deliberate regressions. Keep untrusted proposals outside Git. The candidate importer must separately validate launch, enrollment, scope and exact bytes.

The maintainer also approved implementing a foreground [single-run option](../unattended-factory-operation.md#one-local-proposal-for-issue-40) for the exact issue 40 brief. Reuse the enrollment window validation without creating a Temporal workflow. Bind a separately retained digest to the local job and consume its claim before generation, even on interruption. Implementation approval grants no live run.

## Alternatives

A larger paid request needs separate funding and a qualified transport. A scripted sequence can exercise delivery but cannot establish that a coding worker solved the issue.

## Consequences

Run the [official non-interactive CLI](https://developers.openai.com/codex/noninteractive/) in an empty directory with read-only sandboxing. Set a separate factory CODEX_HOME, force ChatGPT authentication and require [keyring storage](https://developers.openai.com/codex/auth/). Never import an existing login file. Disable shell, plugins, apps, hooks and web search. Exclude API keys from the environment. Stop on failed sign-in or quota errors. Subscription credits and usage are account-managed and cannot be inferred from a successful CLI call.

On 2026-12-18 the maintainer chose pre-login queueing and post-login subscription dispatch. The [controller and login worker](../unattended-factory-operation.md#subscription-queue-on-macos) share a boot ticket. Only the latter needs a graphical macOS session and a container runtime. The fixture simulates the Settings CLI, so actual persistence needs a separate installed check. Never execute the proposal on the controller host.

## Evidence and revisit conditions

See [M7](../unattended-factory-operation.md). Before live use, independently reproduce verification against a restored candidate, pin the worker and verifier, authenticate the issue and base, and enroll a distinct test-only grant. For the unattended route also verify queueing before login and dispatch after login. Foreground runs cannot satisfy that requirement. Require the four existing CI checks, both Codex reviews and Factory Review Policy. Keep F27 human review separate. Reject stale or missing evidence. No change to publication, merge, installation or spending authority.
