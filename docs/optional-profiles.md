# Optional profile support

Native task admission works with optional profiles disabled. Enable a profile
for the exact repository scope and tested capability it supports. A fixture
result describes an isolated experiment. A qualified profile also has a
supported operating procedure for that scope.

## Record a profile's support

Use the profile runbook as its support record. Include the date and factory
revision, the host and pinned dependencies, the enabled roles and resources,
and the allowed effects. Link the operator setup, executable smoke test, and
observed failure cases. Explain how to disable the profile and recover any
retained state or uncertain effects. Record which other services the test
required. Keep private identifiers and credentials out of the record.

When an input changes, retest the affected profile on the new tuple before
extending its support claim. Evidence from another profile or a synthetic
endpoint covers only the behavior it exercised.

The runs below were repeated on December 7, 2026 UTC using the source checkout
at base revision `1a805fb92ef6ef10cab832eec8da4a99bdca598a8299d8a374d6b0917ccc87f8`
with the local fixture changes. The two-repository core recovery test also
passed with no optional profile configured. [Core recovery test](fixture.md#admit-work-and-restart-the-controller)

## Beads and Dolt intake

**Qualified for read-only intake.** The tested tuple is macOS 27.2.1 arm64,
Beads 1.3.4, and Dolt 2.7.3. A trusted local operator can list ready,
unassigned issues and read an exact issue from a freshly initialized
enrolled loopback SQL store. The smoke uses independent stores with
overlapping IDs. It checks that reads preserve each Dolt working root,
rejects a mismatched route, and stops one store while the peer remains
readable. Exact-ID claims with stale readiness remain outside the supported
profile. [Version digests, setup and test](beads-intake.md#qualified-profile)

Disable intake by stopping calls to `factory-beads`. The factory reader
holds no external claim or persistent connector state. After an outage,
verify the selected server and database and rerun the read. Requalify a
replacement topology before using it under the same profile.

## MCP gateway

**Synthetic fixture only.** The tested tuple is macOS 27.2.1 arm64,
Agentgateway 1.8.0, and MCP revision `2025-06-18`. An enrolled fixture
caller can discover and use one fixed read tool and one fixed resource.
The smoke rejects foreign scope and invalid arguments before a call, checks
the separately authenticated upstream, and refuses a drifted schema.
An outage fails the read without retrying. Production integrations and
coding harness access still need separate evidence. [Version, setup and test](mcp-gateway-fixture.md)

Disable this fixture by stopping its disposable gateway and upstream.
Restart from the reviewed manifest and run the smoke again before relying
on a changed tool or resource. The fixture needs no model connection,
task tracker, or factory controller.
