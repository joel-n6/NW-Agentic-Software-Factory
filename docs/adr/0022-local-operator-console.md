# ADR-0022: Local operator console

Status: Proposed
Date: 2026-12-06
Decision authority: Maintainer requested a factory GUI. Acceptance follows protected review.

## Context

The CLI owner socket returns scoped and verified work pages. Operators need a fast way to find active work and pending decisions across repository enrollments. The console needs to keep provider credentials and state-changing decisions inside the existing authority paths.

## Decision

Embed an optional browser console in the Go CLI. Start it explicitly with `factory gui` and an allowlist of enrolled owner sockets supplied by the operator. Use the existing owner-checked list operation. Optionally let the same authenticated browser session edit provider metadata and repository release preferences in an installation owner directory explicitly selected at launch. Require the exact browser origin and current settings revision for writes. Preserve each enrollment's scope when joining pages. Admit browser readbacks only on the exact IPv4 loopback origin with a process-specific random access code. Print the address and access code separately. Keep the bearer in browser memory and use the code again after a full page reload. Bundle the assets so the console needs no front-end build or remote service.

## Alternatives

Temporal UI remains useful for diagnosing workflows. The factory console brings together factory-level state, run identity and evidence across enrollments. The existing CLI remains the documented decision and provider-enrollment surface.

## Consequences

The browser session exposes bounded readbacks of the selected local enrollments. The process must stay open. Broken or partial connections show their status. The console has no standalone backend, workflow engine or browser-based authority for approvals or provider credentials. Provider metadata edits carry no dispatch authority.

For candidate evidence, the operator can supply original task manifests at launch. Keep these manifests server-side and use their request digests to select the exact task. The CLI report validates the enrolled scope and child run as usual. The browser requests the source separately with the report's review digest, and the owner socket checks current access before the CLI renders the verified diff.

The optional release watcher stores source proposals beside the owner settings, keyed by exact repository scope and UTC cutoff. It rechecks the settings revision and window under the same lock as settings saves before recording the first proposal. Restarting the watcher reads that record. The console exposes its provenance and settings revision status for operator review. The record grants no build or release authority.

For the local reviewer path, the installation owner can pin one public signing key per repository scope. The private key stays with the operator. A signed disposition covers the exact PR identity, each separately inspected Codex artifact, two dispositions, and the settings revision. The CLI can retain the most recent disposition for a PR head after rechecking the artifacts. On readback, the console verifies the signature and exposes only the signer, time, and separate decisions for the scoped proposal. Original dispositions and review artifacts remain the audit record.

Public review-check publication is a separate explicit CLI action for one role and approved plan. It uses a dedicated Checks-only App, checks the current PR, and reserves the exact repository, App, head and check name before dispatch. An uncertain effect can be recovered through independent readback. The private settings directory retains that reservation.

The installation owner can pin a release policy editor per repository. When this authority exists, the CLI and browser require the previous editor's signature over the scope, saved settings revision, and previous and proposed policy digests. Verify under the settings lock, including when an edit removes or transfers the authorization.

The same policy can name a candidate selector. A separate signing message covers the retained proposal, its current release window and settings, and the two successful pre-merge check IDs. The CLI checks the protected tip and both review results again before retaining the first signed selection under the settings lock. The console reads back the verified principal. Selection supplies the source for operator review before a separate protected build dispatch.

A repository can pin an independent GitHub reviewer by login and numeric
account ID. Candidate selection and build dispatch require that account's
approval on the exact PR head before merge when the pin is set. During
self-development qualification, the owner readback also verifies the
account's identity and eligibility. Editing the pin uses the same signed
policy update as other governed settings. GitHub enforces its own merge rules.

The CLI build dispatcher accepts a reviewed plan digest and uses a dedicated Actions-only App with an exact repository token. The private settings directory reserves one dispatch attempt per numeric repository ID and cutoff. The workflow names the run with the plan's correlation ID for readback after an uncertain response. An existing reservation fences further dispatches. The workflow still verifies the exact protected source, and publication and attestation verification remain separate.

Each repository can name a release publisher. Before recording an approval, the CLI verifies the downloaded archive and SPDX attestations against the selected build and rechecks the original review results. The publisher signs the repository scope, settings revision, cutoff, signed selection, verified build and asset hashes, prerelease tag, and notes digest. The settings store retains the first approval for the repository and window. The console shows the authorized tag and principal. A separate publication step still needs to verify its effects on GitHub.

Publication readback uses GitHub's public release, Git ref, and asset metadata. The CLI and console require the release to match a dated approval and re-read the release ID, tag, and asset identities before reporting a match. A release can remain mutable after this observation. The readback exposes the reported immutability flag and leaves authority to write or revise a release with the publisher.

Draft staging uses a separate approved plan and a dedicated repository Contents-only App. It checks an existing tag at the signed preview commit, reserves a create attempt by numeric repository ID and tag, and sends a draft-only prerelease request. After a lost response, the same plan can read back that reservation and find a matching App-authored draft. Upload and public promotion remain separate actions.

Each approved asset has its own plan and upload reservation. The adapter uses the retained release ID and original App identity and checks the exact draft and tag. It uploads a verified private snapshot to GitHub's fixed upload origin. Readback requires matching bytes as reported by the asset digest, asset identity, and App attribution. The settings store pins each confirmed asset ID. Keep incomplete uploads reserved for reconciliation.

Attended preview promotion pins the signed build, exact draft, and three retained asset IDs in one plan. Use a reviewed plan digest and require the operator to hold exclusive control of GitHub edits during the operation. Reserve one attempt per numeric repository and release ID. Recheck the draft, tag, notes, and exact asset inventory before the prerelease update. Confirm the public release and the same asset IDs afterward. An existing reservation permits only readback. GitHub's update API leaves a race with independent writers, so the factory needs a controlled write window. The live disposable release trial remains an acceptance gate.

The maintainer requested subscription sign-in from the console for Claude, ChatGPT and Gemini. The console starts only the vendor harness's own sign-in with fixed arguments, outside the browser, and reads back a classified status. Tokens remain in the vendor's credential store. The browser and settings store handle no credential, and the sign-in adds no route or execution authority. Subscription routes still require their own qualification, including where a worker would obtain the credential.

Claude sign-in is started only on macOS, where Claude Code uses the Keychain. Claude Code also includes a `keychain-with-plaintext-fallback` storage mode and can write `.credentials.json` after a Keychain write failure; the console cannot disable that. On 2026-12-10 the maintainer chose to keep macOS Claude sign-in with this residual risk as a documented exception to the F31 no-plaintext-fallback requirement, instead of reporting status only. The fallback has not been reproduced. Revisit if Claude Code offers a Keychain-only mode, or if a plaintext credential file is observed after a console sign-in.

## Evidence and revisit conditions

Cover session authentication, erroneous or changed enrollments, and the two-repository owner-socket fixture. Before adding browser-based decisions or provider enrollment, review how to bind explicit operator intent to the existing scoped authority and private credential paths. [Operator console](../operator-console.md)
