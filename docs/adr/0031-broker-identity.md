# ADR-0031: Opt-in broker identity migration

Status: Proposed
Date: 2026-12-14
Decision authority: Maintainer review for [issue 6](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/6)

## Context

A local ad hoc signature binds the broker to one executable. Rebuilding the
broker for a transport fix changes its Keychain identity. The default
installer correctly refuses that change.

## Decision

Offer a separate Developer ID Application build with a distinct signing
identifier and Keychain service. Explicit adoption pins the Apple team,
direction and both sets of artifacts. Keep the launcher, controller,
prompt, ledger and guard unchanged. Enroll a new item through the native
prompt. Rollback selects the original binary and its original item.
Ordinary upgrades continue to require matching signing requirements.

## Alternatives

Keeping the current broker avoids an identity transition but leaves the
transport fix inactive. Replacing its saved item would make rollback
depend on another manual enrollment.

## Consequences

The service can trust other broker builds signed by that Apple team for
the new identifier. Protect team signing authority accordingly. The
operator must track two items and decide when to retire the legacy one.
Removing the active connection leaves the other item intact.

## Evidence and revisit conditions

See the [operator procedure](../credential-broker.md#developer-id-transition).
Synthetic experiments with a separate account established feasibility.
Qualify the distinct service with the exact reviewed artifacts before
activation. Revisit on team changes or Keychain policy changes.
