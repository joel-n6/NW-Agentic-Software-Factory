# ADR-0018: Unattended credential use for preapproved provider requests

Status: Proposed
Date: 2026-12-05
Decision authority: The maintainer requested an unattended credential broker in PR #101. Acceptance follows protected review.

## Context

The prior Keychain implementation enrolled the OpenAI provider key from a general-purpose interpreter. The Keychain could trust unrelated programs using that same interpreter. The factory needs one enrollment and unattended use across multiple explicitly funded launches.

## Decision

On macOS arm64, run a dedicated, hardened native broker in a separate standard login account. Give its Keychain item an explicit application-specific access list. Install the executable in a root-owned location. Only the broker constructs the outbound provider connection. A client supplies its launch bearer and a request over a Unix socket. Policy reconstructs the reviewed projection and atomically reserves its full worst-case cost before credential access. An operator can preapprove several exact launches in one operation; the serve interface cannot authorize new grants. [Broker runbook](../credential-broker.md)

The broker checks the controller's journal using an inherited read-only ACL and the existing step lock. It pins the journal identity, controller UID, worker request and profile. It accepts a running observation and a matching managed launch. Cancellation and reservation compete for the same lock, so a canceled launch cannot start a new charge. The controller continues to own its journal. The broker remains the only writer of the spending ledger.

Canceling an approved launch records permanent revocation in the broker's independent checkpoint. Restoring the worker journal cannot reopen that grant. The authenticated controller can revoke its own approvals through a separate control socket on the host. The broker operator can recover a lost acknowledgement. Before worker start, cancellation requires both a local no-dispatch record and a durable broker record that closes this launch for this controller, even if approval has yet to arrive. A reservation already committed retains its original spending and recovery rules.

## Alternatives

Per-use Keychain confirmation interrupts unattended runs. A helper that emits a key gives the caller continued access outside the approved request. Keeping the key in an operator-controlled VM also gives the VM administrator access to it. The broker reuses the existing spend ledger, worker and task projection while placing the final TLS request in the credential holder.

## Consequences

The authenticated provider is inside the credential trust boundary. It issues the project key and receives it in the HTTP Authorization header. The broker confines local use of the key to approved requests. Its response filter addresses accidental literal reflection. Containment against a provider that intentionally discloses its own credential would require a different provider authorization mechanism, such as a provider-enforced, single-request credential.

Operators maintain a separate account and an unlocked user Keychain. The local build's signature can change on upgrade. Expired grants and rejected or unresolved operations keep the ledger conservative. Worker, provider, network and pricing expansions require independent qualification.

## Evidence and revisit conditions

Recheck application-specific Keychain access, duplicate/equivalent grants, concurrent reservations, approved peer identity and worker response compatibility on each supported build. The previous live result used the historical gateway. Revisit the host design when qualifying logged-out operation, distributed workers, another credential store or another provider.
