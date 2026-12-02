# Verifying a release candidate

The [manual candidate workflow](../.github/workflows/release-candidate.yml)
packages the macOS arm64 host binaries from a reviewed commit at the tip of
protected `main`. It uses an unprivileged GitHub-hosted builder and a separate
GitHub-hosted signer with no checkout. Before upload, the builder exercises an
installation from the archive with a pinned Temporal CLI and two disposable
repositories. The signer verifies the archive and
SPDX file after downloading the build artifact by ID from the same run. It
rechecks the protected branch before signing and binds both the SLSA build
provenance and the SPDX SBOM to the exact archive bytes.

Choose the reviewed full commit ID independently before dispatching. In the
canonical repository's **Release candidate** workflow, use **Run workflow**,
select `main`, and supply that ID as `revision`. If `main` advances before the
signing check, review and dispatch the new revision. The workflow stores the
archive, checksum and SBOM as temporary run artifacts and associates
attestations with the repository. It creates no release, tag, or deployment.
An attestation proves the archive's build identity and binds the inventory.
Installation, qualification and activation have their own acceptance checks.

For a completed successful run, set `revision` to the independently reviewed
commit and `run_id` to its GitHub Actions run ID. Use the build artifact name
shown in the run, including its attempt suffix. Run each command successfully
before proceeding in a new directory.

```sh
repo=joel-n6/NW-Agentic-Software-Factory
archive=nw-agentic-software-factory-darwin-arm64.tar.gz
artifact=release-candidate-darwin-arm64-1 # Set this to the build's exact artifact name.
workflow="$repo/.github/workflows/release-candidate.yml"

gh run view "$run_id" --repo "$repo" --json event,headSha,status,conclusion \
  | jq -e --arg revision "$revision" \
    '.event == "workflow_dispatch" and .headSha == $revision and .status == "completed" and .conclusion == "success"'
gh run download "$run_id" --repo "$repo" --name "$artifact"
shasum -a 256 "$archive" | cmp - "$archive.sha256"

gh attestation verify "$archive" --repo "$repo" --signer-workflow "$workflow" \
  --source-ref refs/heads/main --source-digest "$revision" --signer-digest "$revision" \
  --deny-self-hosted-runners
gh attestation verify "$archive" --repo "$repo" --signer-workflow "$workflow" \
  --source-ref refs/heads/main --source-digest "$revision" --signer-digest "$revision" \
  --deny-self-hosted-runners --predicate-type https://spdx.dev/Document/v2.3 \
  --format json > verified-sbom.json
jq -e --slurpfile downloaded "$archive.spdx.json" \
  'any(.[]; .verificationResult.statement.predicate == $downloaded[0])' verified-sbom.json
```

Require both verification commands and the SBOM comparison to pass before
using the archive. Account for the run artifact's 14-day retention when
keeping candidate evidence. A local archive or checksum is useful for
reproduction, while the signed attestations come from the hosted workflow.
[GitHub attestation verification](https://docs.github.com/en/actions/how-tos/secure-your-work/use-artifact-attestations/use-artifact-attestations) ·
[GitHub CLI verification flags](https://cli.github.com/manual/gh_attestation_verify)
