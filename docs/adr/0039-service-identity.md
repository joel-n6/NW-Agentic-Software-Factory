# ADR-0039: Keep a distinct Developer ID identity for each unattended macOS role

Status: Accepted
Date: 2027-01-01
Decision authority: Maintainer approval of Developer ID migration for [#65](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/65). Live qualification remains separate.

## Context

Rebuilding a locally signed helper for each PR changes its identity. Keychain may require new permission even when the operator previously allowed the old executable. A personal signature also requires a person by design.

## Decision

Extend [the broker approach](0031-broker-identity.md) to four separate hardened local executables. Pin the Apple team and role identifier, require the standard Developer ID Application designated requirement, and verify each approved binary digest independently. Keep the review and acceptance decision keys in separate new System Keychain items. Retain separate publisher, review and evidence App keys under [ADR-0033](0033-prelogin-app-enrollment.md). Exercise replacement, denial and rollback before changing live trust. Use the [service procedure](../unattended-factory-operation.md#developer-id-service-migration).

Only [delegated work](0032-unattended-operation.md) may use service decisions. Preserve human decisions for supervised work. Never sign arbitrary inputs or embed a PR, plan or commit in a rebuilt signing helper. Revalidate evidence for each head. Keep all seven checks mandatory.

## Alternatives

An ad hoc signature changes with each build. Sharing one signer would collapse separation of duties. Giving unattended workers access to an owner's signing identity would misrepresent the decision.

## Consequences

A different build with the same authorized Apple team and identifier can satisfy the Keychain requirement. Control access to the Developer ID key separately from workers. Keep reviewed build digests, root-owned installation paths, explicit grant pins and revocation checks. Preserve the supervised path and prior items for rollback.

## Evidence and revisit conditions

Require isolated synthetic rehearsal, then an eligible protected merge without operator involvement under [#69](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/69). Stop on identity drift, an interactive prompt, missing evidence or an unexpected producer. Revisit before changing teams or distributing these local builds.
