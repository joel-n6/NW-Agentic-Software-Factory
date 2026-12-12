# ADR-0018: Unattended credential use for preapproved provider requests

Status: Proposed
Date: 2026-12-05
Decision authority: The maintainer requested an unattended credential broker in PR #101. Acceptance follows protected review.

## Context

The prior Keychain implementation enrolled the OpenAI provider key from a general-purpose interpreter. The Keychain could trust unrelated programs using that same interpreter. The factory needs one enrollment and unattended use across multiple explicitly funded launches.

## Decision

On macOS arm64, run a dedicated, hardened native broker in a separate standard login account. Give its Keychain item an explicit application-specific access list. Install the executable in a root-owned location. Each installation serves one administrator-enrolled controller account, which can supervise multiple isolated workers and repositories. A private macOS directory grants that account exclusive client traversal to the broker sockets. Each listener also checks the kernel-reported UID and limits connection attempts independently. Only the broker constructs the outbound provider connection. A client supplies its launch bearer and a request over a Unix socket. Policy reconstructs the reviewed projection and atomically reserves its full worst-case cost before credential access. An operator can preapprove several exact launches in one operation; the serve interface cannot authorize new grants. [Broker runbook](../credential-broker.md)

Each funded grant explicitly delegates worker-liveness reporting to its named controller UID through `worker_liveness_authority`. In this single-host design the controller supervises the guest and owns its journal. The broker reads that controller's recent running observation under the step lock and verifies the pinned journal, request and profile. The broker independently controls the provider key, permitted request, spending ledger and revocations.

Canceling an approved launch records permanent revocation in the broker's independent checkpoint. Restoring the worker journal cannot reopen that grant. The authenticated controller can revoke its own approvals through a separate control socket on the host. The broker operator can recover a lost acknowledgement. Before worker start, cancellation requires both a local no-dispatch record and a durable broker record that closes this launch for this controller, even if approval has yet to arrive. A reservation already committed retains its original spending and recovery rules.

Credential readiness uses a third, controller-only local socket, independent
of the gateway and cancellation listeners. A deadline-bound child of the
installed broker reads the selected Keychain item and returns only one status
byte. A stalled read cannot occupy a cancellation connection or the long-lived
broker process. Administrator-approved enrollment similarly performs its
Keychain write in a bounded child; a timeout remains unconfirmed and requires
an exact-match retry before the operator relies on the saved key.
The readiness child verifies its installed account, executable and vault mode
without scanning mutable spending files. Broker shutdown cancels and reaps an
active readiness child before the service exits.
The child checks that its vault selection still matches the running broker's
startup choice and disables core dumps before reading the credential.
The System boot service requires its protected vault marker at startup;
absence cannot select the legacy login vault. Enrollment distinguishes a
known incompatible Keychain ACL from a timeout with an unknown outcome.
Broker operator commands refuse the login vault while the System boot service
is installed. ACL inspection failures remain unconfirmed.
A malformed existing key under the expected ACL is a conflict after a
duplicate enrollment attempt, since retrying cannot replace that item.

The proposed logged-out profile uses the same broker account and access
boundary. An administrator selects System Keychain on initial installation
and approves both the hardened binary and the exact system launchd service.
The service runs as the dedicated account. The selected vault still
requires the exact broker application ACL. The controller desktop sends the credential through the native enrollment prompt.
A fresh installation still requires a reboot qualification.
[System Keychain installation](../credential-broker.md#install-the-broker-with-system-keychain)

## Alternatives

Per-use Keychain confirmation interrupts unattended runs. A helper that emits a key gives the caller continued access outside the approved request. Keeping the key in an operator-controlled VM also gives the VM administrator access to it. The broker reuses the existing spend ledger, worker and task projection while placing the final TLS request in the credential holder.

## Consequences

The authenticated provider is inside the credential trust boundary. It issues the project key and receives it in the HTTP Authorization header. The broker confines local use of the key to approved requests. Its response filter addresses accidental literal reflection. Containment against a provider that intentionally discloses its own credential would require a different provider authorization mechanism, such as a provider-enforced, single-request credential.

Operators maintain a separate account and an unlocked user Keychain. The local build's signature can change on upgrade. Expired grants and rejected or unresolved operations keep the ledger conservative. Worker, provider, network and pricing expansions require independent qualification.

The operator trusts the enrolled controller to report worker state accurately. A compromised controller holding the launch bearer could spend that exact grant without a running worker. Operators who require proof of guest execution independent of the controller need a different attestation authority before funding such a deployment.

## Evidence and revisit conditions

Recheck application-specific Keychain access, duplicate/equivalent grants, concurrent reservations, approved peer identity and worker response compatibility on each supported build. The previous live result used the historical gateway. Revisit the host design when qualifying logged-out operation, distributed workers, another credential store or another provider.
