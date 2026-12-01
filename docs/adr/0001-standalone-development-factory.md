# ADR-0001: Standalone development factory

Status: Accepted
Date: 2026-12-01
Decision authority: Joel Nelson's explicit project scope and public repository selection

## Context

The owner wants an open-source factory that develops software, including Cruuvo. Embedding the factory in an application would couple its lifecycle, authority, and adoption to that product.

## Decision

Develop this project independently at [NW-Agentic-Software-Factory](https://github.com/joel-n6/NW-Agentic-Software-Factory). Give it its own backlog, release lifecycle, fixtures, credentials, and task namespace. Enroll target repositories explicitly. The factory is outside the applications it builds. Public contributors must not need a private tracker, product repository, or paid model account to exercise the deterministic fixture.

## Alternatives

An application subsystem would reuse its deployment but exclude independent adoption. Private workspace scripts would be quick to start but difficult to reproduce publicly. Both fail the stated project scope.

## Consequences

Maintain the factory's own setup, documentation, and release process. Cross-repository work needs explicit enrollment and scoped access. Initial files describe the design; no runtime or supported provider integration exists yet.

## Evidence and revisit conditions

Owner directions on 2026-12-01 specified a standalone public development factory, separate tracking, and this repository. [The architecture](../architecture.md) and [F01](../implementation-plan.md) implement that scope. Any change that embeds the factory in a target application requires a new owner decision.
