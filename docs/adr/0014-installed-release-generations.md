# ADR-0014: Activate one installed CLI and daemon generation at a time

Status: Proposed
Date: 2026-12-03
Decision authority: Pending maintainer review

## Context

The installation owns repository claims and Temporal histories that must survive upgrading the factory itself. A two-project rehearsal preserved those records when the executable pair changed. An old CLI could still submit work and an already-running daemon could still complete it. In that layout the readiness check also accepted a mixture of independently valid executables. [Release rehearsal](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/74#issuecomment-7371812371)

## Decision

On the single-host profile, give each activation a fresh generation identifier. Its record binds the installation, both executable digests and the preceding generation. Install fixed launchers that resolve one selected generation and execute the corresponding immutable path. The operator selects an independently verified pair by both checksums and names the generation they expect to replace.

An installed CLI pins its generation for the duration of an operation. A daemon pins its generation for the lifetime of its poller and owner socket, including shutdown of in-flight callbacks. These processes share an operating-system lock on the private installation directory. Activation takes that lock exclusively, verifies the expected generation and the pair, flushes the new files, and atomically changes one selection. A busy installation refuses the transition. The operator drains the installed processes before retrying.

Rollback selects the two binaries from a retained predecessor and creates a new generation for them. An executable invoked from an earlier generation stays retired even when its exact bytes are selected again. Repository ownership, enrollment epochs, run histories and effect evidence retain their existing identities. Candidates have no access to the release command or installation directory.

## Alternatives

Switching two aliases independently allows a reader to see a mixed pair. A shared pointer alone selects both files but leaves resident processes active. A generation check at every activity and effect could support overlapping releases, at the cost of coordinating each effect boundary. The single-host alpha can tolerate a brief interruption while pollers drain. The operating system already provides the lock and releases it when a process exits.

## Consequences

Fresh generation-aware installations retain an executable pair and descriptor for each activation. Operators must budget disk space for retained generations and back up the entire installation. Restore into a private directory after stopping all services. The standalone worker, model gateway, MCP gateway and external services have their own lifecycles. Before switching, the operator must reconcile outstanding external effects or establish that the new release can observe them.

Older flat installations can keep running their original pair. An in-place conversion would need to establish that every older process has drained before granting the new layout authority. The release command refuses a flat installation. The authority to activate a real release remains with the installation owner.

## Evidence and revisit conditions

The [operator procedure](../fixture.md#switch-the-installed-release) describes exact selection, recovery and rollback. Revisit process-lifetime locking if the release must serve new submissions during upgrades, or if more than one host can own an installation. F27 still requires a factory-produced code change, independent human review, a protected merge and activation of the artifact built from that merge. [Factory self-development qualification](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/74)
