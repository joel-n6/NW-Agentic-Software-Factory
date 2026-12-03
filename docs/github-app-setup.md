# Verify a GitHub App installation for a disposable target

Use a dedicated GitHub App on the account that owns two disposable public
repositories. This check exercises the App's access to one enrolled repository
and one publication effect. The local Git bundle handoff works without an App.

## Register and install the App

1. In the personal or organization settings of the repository owner, open
   **Developer settings**, then **GitHub Apps**, and register a new App. Select
   **Only on this account**. Leave webhooks inactive and skip user authorization.
2. Under repository permissions, set **Contents** and **Pull requests** to
   **Read & write**. Keep GitHub's required **Metadata** read permission. Leave
   other repository, organization and account permissions unset.
3. From the App settings, open **Install App**. Select the owning account and
   **Only select repositories**. Select exactly the two disposable repositories.
   Keep the App outside branch protection and ruleset bypass lists.
4. Generate a private key in the App's general settings. Store it in your
   local secret store or in an owner-only file outside every checkout and
   factory state directory. The signer handles the private key. The factory
   reads only a short-lived signed App JWT through standard input.

[Register an App](https://docs.github.com/en/apps/creating-github-apps/registering-a-github-app/registering-a-github-app) ·
[Install an App](https://docs.github.com/en/apps/using-github-apps/installing-your-own-github-app) ·
[Manage App keys](https://docs.github.com/en/apps/creating-github-apps/authenticating-with-a-github-app/managing-private-keys-for-github-apps)

## Record the exact identities

Record the numeric **App ID** and the **Client ID** from the App's general settings.
The Client ID is the signing issuer in the example below. Get the numeric
**installation ID** from the URL when you open **Configure** on the installed
App in the owning account's settings. Record the numeric **account ID** of
that user or organization and the numeric **repository ID** of each target.

The operator can read those IDs with the GitHub API. Set `account_endpoint`
to `users/OWNER` for a personal account or `orgs/OWNER` for an organization.
Set `repo` to the target's `OWNER/REPO` and `app_slug` to the App's slug.

```sh
gh api "$account_endpoint" | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])'
gh api "repos/$repo" | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])'
gh api "users/${app_slug}%5Bbot%5D" | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])'
```

The last output is the App bot's numeric **user ID** for a future draft
reconciliation intent. The **check App ID** in the target is the check
producer's `app.id` from an independently reviewed check run. Keep both IDs
distinct from the publisher's App and installation IDs.

Save the following JSON as the operator-reviewed installation file. Replace
the example IDs with the actual ones. Use decimal strings for numeric IDs.

```json
{
  "schema_version": 1,
  "app_id": "123456",
  "installation_id": "234567",
  "account_id": "345678"
}
```

For each disposable repository, use its local enrollment and a separate
operator-reviewed [publication target](github-draft-observation.md#preflight-before-creating-a-branch-or-draft).
Pin the exact enrolled base, candidate head, repository ID and expected check
identity. Use the same numeric repository ID for the base and head
repositories. Leave the draft number and ID out before publication. Set the
target deadline in UTC within the current enrollment's validity window.
[Get a user](https://docs.github.com/en/rest/users/users#get-a-user) ·
[Get an organization](https://docs.github.com/en/rest/orgs/orgs#get-an-organization) ·
[Get a repository](https://docs.github.com/en/rest/repos/repos#get-a-repository) ·
[Get a check run](https://docs.github.com/en/rest/checks/runs#get-a-check-run)

## Run the credential scope check

Set `enrollment`, `target` and `installation` to the reviewed JSON paths. Run
the check once with `effect=push` for **Contents write**, then repeat with
`effect=draft` for **Pull requests write**. Do this independently for each
disposable target.

Use a trusted signer that sends an RS256 App JWT only through the pipe. The
following Bash example uses OpenSSL and jq. Set `app_client_id` and
`app_key_path` on the trusted host before running it. Keep shell tracing off.

```bash
(
  set +x
  set -euo pipefail
  base64url() {
    openssl base64 -A | tr '/+' '_-' | tr -d '='
  }
  sign_app_jwt() {
    local now header claims unsigned signature
    now=$(date +%s)
    header=$(printf '%s' '{"alg":"RS256","typ":"JWT"}' | base64url)
    claims=$(jq -cn --arg iss "$app_client_id" --argjson iat "$((now - 60))" \
      --argjson exp "$((now + 300))" '{iss: $iss, iat: $iat, exp: $exp}' | base64url)
    unsigned="$header.$claims"
    signature=$(printf '%s' "$unsigned" | openssl dgst -sha256 -sign "$app_key_path" | base64url)
    printf '%s.%s\n' "$unsigned" "$signature"
  }
  sign_app_jwt | factory draft-app-check --enrollment "$enrollment" \
    --target "$target" --installation "$installation" --effect "$effect" --app-jwt-stdin
)
```

GitHub authenticates the App JWT on its installation endpoints. The factory
verifies the selected installation and attempts one live installation token
issuance, restricted to the selected repository and effect. It checks the
returned permissions and accessible repository, then immediately requests
revocation. The command publishes no branch or PR. GitHub may still allow
ordinary public reads outside the selected repository.

The command emits a JSON receipt even for a refused or uncertain scope check.
If you script this step, save its standard output and test the receipt with
`jq -e '.state == "verified" and .mint_status == "issued" and .revocation_status == "revoked"' receipt.json`.
If the mint is `attempted_unknown` or an issued token's revocation is
`unconfirmed`, treat the token as potentially active until it expires.
Use the recorded `expires_at` when available. GitHub documents installation
tokens as valid for one hour. Let any potential token expire before
repeating the check.
[Generate an App JWT](https://docs.github.com/en/apps/creating-github-apps/authenticating-with-a-github-app/generating-a-json-web-token-jwt-for-a-github-app) ·
[Get the App's repository installation](https://docs.github.com/en/rest/apps/apps#get-a-repository-installation-for-the-authenticated-app) ·
[Create an installation token](https://docs.github.com/en/rest/apps/apps#create-an-installation-access-token-for-an-app) ·
[Revoke an installation token](https://docs.github.com/en/rest/apps/installations#revoke-an-installation-access-token)

Before any branch or draft write, have an authorized repository operator
independently verify effective Actions and branch policy, including inherited
organization settings, runner eligibility, token and secret access and the
required check producer. Use the
[disposable target runbook](github-draft-observation.md#prepare-the-two-disposable-actions-targets)
to review the exact workflow and protected review requirements. The App scope
receipt supplies credential evidence. To use the staged candidate publisher,
prepare its own approval and follow the
[installed draft procedure](github-draft-observation.md#create-one-draft-from-an-operator-staged-candidate).
Before minting a draft token, the publisher also inspects the installation's
permission grant. An added permission such as Administration blocks the write
even if GitHub could issue a narrower token for the current request.
The live publication path still requires qualification on the two targets.
