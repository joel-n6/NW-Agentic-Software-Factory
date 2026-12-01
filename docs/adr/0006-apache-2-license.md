# ADR-0006: Apache-2.0 project license

Status: Accepted
Date: 2026-12-01
Decision authority: License selection delegated by Joel Nelson's request to choose and add the project license

## Context

The owner wants a public open-source project that people can use, adapt, and contribute to. The repository needs explicit reuse terms, including commercial use, without requiring a hosted vendor service.

## Decision

Apply the unmodified [Apache License 2.0](../../LICENSE) to this project's original material and include [NOTICE](../../NOTICE). Retain applicable third-party license and attribution requirements. This repository's license does not relicense upstream components, hosted services, model weights, or provider access.

## Alternatives

MIT is a simpler permissive option. Apache-2.0 additionally states a contributor patent grant and its termination conditions. Strong copyleft would place different requirements on downstream distribution; that is not the selected adoption model. A source-available restriction would conflict with the requested open-source project.

## Consequences

Commercial forks are permitted under the license. Contributors and redistributors must follow its notice and other conditions. The license grants no trademark rights. Dependency and bundled-artifact reviews remain necessary.

## Evidence and revisit conditions

The owner explicitly delegated license selection on 2026-12-01. The [Apache text](https://www.apache.org/licenses/LICENSE-2.0) is the governing source. Revisit only through a maintainer decision accounting for contributor rights; changing future distribution does not revoke existing grants.
