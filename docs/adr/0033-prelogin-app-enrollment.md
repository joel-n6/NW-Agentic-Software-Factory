# ADR-0033: Require separate pre-login GitHub identities

Status: Accepted
Date: 2026-12-16
Decision authority: The maintainer approved three new private, factory-only Apps with direct Keychain enrollment. Pre-login operation remains mandatory. Live qualification is pending.

## Context

[ADR-0032](0032-unattended-operation.md) delegates an exact task to a machine. On macOS the acceptance and decision keys can work before login. They do not authenticate either GitHub App. The supervised publisher and review keys belong to a login Keychain. A synthetic nonexportable RSA item could not be copied to a second Keychain with the native copy API. The GitHub CLI also needs a separate authenticated read path.

## Decision

Preserve both existing supervised Apps, their installations and the rules on main. Stage three separate private Apps, each installed only on the factory repository. Keep all seven checks mandatory with no bypass. Before admission, verify that the isolated branch pins all three review checks to the new review App and preserves the four original CI producers. A changed App ID invalidates prior grants. Require successful operation after macOS boots and before any desktop login. Keep disk unlock and machine startup outside the controller. Never disable disk encryption to start a run.

1. Register each new App through the GitHub manifest flow. Request Contents and Pull requests write for the publisher, Checks write for the reviewer, and only read permissions for the evidence reader. Disable webhooks. Validate the owner, exact role permissions, identity and repository selection. Only accept a reviewed provisioning path delivering key material directly to protected storage without a plaintext file, clipboard, shell argument, browser cache, transcript or log. Do not acquire browser sessions or export the supervised keys. If the issuance channel cannot meet these requirements, keep the grant disabled.
2. Use separate signing-only, nonexportable System Keychain items. Bind each item to exactly one reviewed executable. The controller signs as publisher. Only the review service signs for Checks. A separate reader executable owns the third key. The independent acceptance helper has neither App key. Preserve separate Ed25519 identities for acceptance and service decisions.
3. Verify GitHub's fingerprint against the public key using GitHub's documented encoding. Separately compute each factory pin over the PKCS#1 RSA public DER. Bind all three pins and App and installation IDs, the account, repository, issue, criteria, base and scope in the existing editor-signed policy change. Refuse shared keys and mismatched installations. Require fresh authorization after rotation.
4. Use a separate read-only service identity for evidence. Restrict it to the one repository and the required REST reads and fixed GraphQL history query. Verify it before admission as the service user without a GUI session. Do not inherit personal CLI credentials or send a write token to the reader. Never retry anonymously. The current signed-in CLI adapter does not establish this pre-login capability.
5. Before creating a journal or public branch, require live reads, independent identity checks and a fixed challenge in each signer. Before live enrollment is qualified, also verify each App against GitHub and test repository scope, permissions and revocation. A local challenge alone cannot prove that GitHub still accepts a key. Keep per-effect scope verification and the protected merge gate.
6. Start only after boot evidence, grant validation and supervised rollback are complete. A missing, ambiguous or revoked identity holds the run. Preserve the journal and reconcile prior effects. Return to supervised operation by revoking delegation and stopping dispatch. Retire only the extra trial keys after reconciliation.

## Alternatives

GitHub's [existing App key flow](https://docs.github.com/en/apps/creating-github-apps/authenticating-with-a-github-app/managing-private-keys-for-github-apps) downloads a private PEM. Saving it in a temporary directory and deleting it later violates this project's storage rule. The [manifest flow](https://docs.github.com/en/apps/sharing-github-apps/registering-a-github-app-from-a-manifest) registers a new App and changes the identity. The maintainer accepted the identity change because the manifest exchange can deliver the key directly to the native importer in memory. Abort on any unexpected redirect or identity mismatch. Never emit the conversion response.

A user-session bridge would require login after restart. The service must also avoid [GitHub CLI login's plaintext fallback](https://cli.github.com/manual/gh_auth_login). A new external vault would need an independently authorized trust boundary and a verified issuance path.

## Consequences

The service can remain installed and supervised indefinitely. A missing provisioning or read capability must be visible before the one-shot trial is consumed. Historical grants without signing pins can be inspected but cannot authorize a new unattended run. A signed code update can change Keychain access. Rehearse the exact replacement and rollback before deployment.

## Evidence and revisit conditions

See [the pilot evidence and remaining gates](../unattended-factory-operation.md#pre-login-signing-evidence), [F41](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/65) and [F45](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/69). Revisit rotation when GitHub supports no-file issuance for existing Apps. Until then, replacement requires a new identity, fresh grant and producer verification. An enrolled reader, protected review, authenticated live drill and measured issue-to-merge run are still required.
