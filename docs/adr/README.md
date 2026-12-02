# Architecture decision records

Record decisions that would be expensive or risky to reverse: task ownership, persistence, authority, workflow contracts, integration boundaries, and required dependencies. Capture context, alternatives, consequences, evidence, and conditions for revisiting the choice. Routine code edits need no ADR.

Create the next numbered file from [the template](template.md) and add it to the index below. Status is **Proposed**, **Accepted**, **Rejected**, or **Superseded**. A maintainer accepts a proposed decision through review and records the decision authority. Agent capability or a passing test cannot promote a proposal. The initial Accepted records document explicit project scope and a license selection delegated by the owner; the technology choices remain Proposed.

Accepted means the project has chosen a direction, not that the implementation exists or has passed qualification. Keep implementation and qualification evidence separately linked to the relevant issue/release. Preserve accepted rationale; a material replacement gets a new ADR and a reciprocal supersession link. Update the architecture, plan, tests, and index affected by a decision in the same change. The documentation checker validates record identity, status, required sections, and index coverage; humans review the merits and authority evidence.

| Record | Status | Decision |
| --- | --- | --- |
| [0001](0001-standalone-development-factory.md) | Accepted | Standalone software development factory |
| [0002](0002-durable-orchestration.md) | Proposed | Go controller with Temporal orchestration |
| [0003](0003-task-and-integration-ownership.md) | Proposed | Task authority and optional integration boundaries |
| [0004](0004-worker-and-publication-boundaries.md) | Proposed | Interchangeable workers and separate publication authority |
| [0005](0005-repository-boundaries.md) | Proposed | One module with enforceable package boundaries |
| [0006](0006-apache-2-license.md) | Accepted | Apache-2.0 project license |
| [0007](0007-independent-gateways.md) | Proposed | Separate managed model and MCP gateway profiles |
| [0008](0008-versioned-harness-profiles.md) | Proposed | Versioned harness profiles and two skill scopes |
| [0009](0009-isolated-repositories-and-factory-first.md) | Accepted | Isolated repositories and factory-first adoption order |
