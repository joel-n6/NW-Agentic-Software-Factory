# Verifying a release candidate

The [manual candidate workflow](../.github/workflows/release-candidate.yml)
packages the macOS arm64 host binaries from a reviewed commit at the tip of
protected `main`. It uses an unprivileged GitHub-hosted builder and a separate
GitHub-hosted signer with no checkout. The builder uses separate clean
checkouts and empty compiler caches for two builds of the exact revision.
The archive bytes and checksum files must match before the builder creates
the SPDX inventory. Before upload, the builder exercises an installation
from that archive with a pinned Temporal CLI and two disposable
repositories. It starts the installed browser console, checks the embedded
page and assets, and compares each authenticated evidence export with the
owner CLI. The smoke test verifies that an unauthenticated request and a
request through the other repository's connection both fail. It also parks
the evaluation, checks a fresh install from the same archive, and restores
the two original runs from the recovered SQLite evaluation. The signer verifies the archive and SPDX file after downloading the build artifact by ID from the same run. It
rechecks the protected branch before signing and binds both the SLSA build
provenance and the SPDX SBOM to the exact archive bytes.

Choose the reviewed full commit ID independently before dispatching. In the
repository's **Release candidate** workflow, use **Run workflow**, select
`main`, and supply that ID as `revision`. The repository must be public and its
default branch must be protected `main`. An ineligible dispatch fails before
checkout or signing. If `main` advances before the signing check, review and
dispatch the new revision. The workflow stores the
archive, checksum and SBOM as temporary run artifacts and associates
attestations with the repository. It creates no release, tag, or deployment.
An attestation proves the archive's build identity and binds the inventory.
Installation, qualification and activation have their own acceptance checks.

The first verified candidate was built from protected commit
`9af7270a4a8e572fc69817ef01ff67458be010b6fcc6947bc4b47829c5f468bd`.
The hosted macOS arm64 archive and two independent local builds had SHA-256
`a75abbdd58cb3a3d3a27df8b55f743db6a9197b4d912931422ca71b68f682e8e`.
Both signatures identified the same workflow attempt. The signed SPDX inventory
matched the download and all five binary hashes. An independent installation
from the downloaded archive completed and verified a task in each of two
separately enrolled projects. [Hosted build and signatures](https://github.com/joel-n6/NW-Agentic-Software-Factory/actions/runs/47027277796/attempts/1) · [Qualification record](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/43#issuecomment-7366594127)

The next Mac evaluation used protected revision
`e7b3757b558a7cca0c71f8f385872faac2ac50f2c86dd704be1d971f0da20465`.
The archive SHA-256 is
`0b162851712bd933927cc8edbaf619662181805cd8236707eb16d02f62b0179f`.
The SPDX file SHA-256 is
`0c8cb1b094530ed14b5ee1d755b144c3d3a750206032092ee7acb9d87b4c01b2`.
On December 7, 2026, an independent check verified both attestations against
attempt 1 and matched the entire downloaded SPDX file to the signed
predicate. The downloaded archive completed two project-scoped deterministic
runs through the pinned local SQLite profile. A cold reinstall generated a
distinct installation ID. Restoring the parked evaluation recovered both
runs and preserved its selected generation and Git identities. The live
coding and PostgreSQL recovery gates have separate evidence. [Hosted build](https://github.com/joel-n6/NW-Agentic-Software-Factory/actions/runs/47556153513/attempts/1) · [Install and recovery smoke test](distribution.md#exercise-the-installed-archive)

Two clean local builds of protected revision
`5c0e68adadf728beb3c4ca311dad4a8aef415e94e3f204037a1ed7a4a63b0a4d`
produced the same Darwin arm64 archive with SHA-256
`00925d11b1794f1fd2deefa7b33f49bcee70da81bcbe4e9fe04c5ac9e68bc095`.
The packaged executables completed both projects' deterministic owner-socket
checks. A separate reinstall restored both original runs and their recorded
Git and release identities. The installed synthetic delivery used the exact
archive. It exercised rejection, repair, clarification, verified bundle
handoff, independent restore, and cold evidence readback. Hosted build
attestations and a live task from this installation are pending. [Protected revision](https://github.com/joel-n6/NW-Agentic-Software-Factory/commit/5c0e68adadf728beb3c4ca311dad4a8aef415e94e3f204037a1ed7a4a63b0a4d)

A public fork can run the workflow on its own protected default `main` after
enabling Actions for that fork. Its attestations identify the fork and its
workflow. The GitHub CLI example below accepts only the canonical
repository and signer. To verify a fork's candidate, independently review and
pin the fork's exact repository, workflow, and source revision before using
the same verification procedure with those identities.

On December 11, 2026, the workflow built protected revision
`bbb53639bef1c3af420b95937600300bb7d3185d223930f7684bd589f9c26d51`.
The archive SHA-256 is
`3d86b3df81c38212862700d2d7d9c7084b3a75b910c7f00aa91f494d922753f3`.
The SPDX file SHA-256 is
`f04a556402f57fa6291209bba58387f2f001f904054f11089ae11ca3de358a46`.
An independent check verified both attestations against attempt 1 and matched
the downloaded SPDX file to the signed predicate. The downloaded archive passed
the clean installation, reinstall, console and owner-socket checks, then
completed one funded live task and passed the
[PostgreSQL recovery drills](postgres-recovery.md#restore-results-for-the-signed-bbb5363-archive).
The owner published these files unchanged as
[v0.1.0-alpha.1](https://github.com/joel-n6/NW-Agentic-Software-Factory/releases/tag/v0.1.0-alpha.1).
[Hosted build](https://github.com/joel-n6/NW-Agentic-Software-Factory/actions/runs/48894180757/attempts/1) · [Live result](credential-broker.md#first-live-broker-result)

## Verify a selected build with the factory CLI

For a [signed release selection](operator-console.md#select-a-scheduled-candidate), use `factory release build-status` to identify the exact Actions artifact. Download and extract it to a fresh local directory. Run the following with the [reviewed native GitHub CLI and temporary token](#verify-a-manually-reviewed-build-with-the-factory-cli):

```sh
factory release verify-build --settings "$settings_dir" \
  --project "$project_id" --repository "$repository_id" --source "$source_id" \
  --revision "$settings_revision" --run-id "$run_id" --attempt "$attempt" \
  --download-dir "$candidate_dir" --gh-binary "$gh_binary" --gh-sha256 "$gh_sha256"
```

The command checks the selected build before and after verification and verifies both GitHub attestations against one private snapshot of the archive. It checks the numeric repository ID, source and signer revisions, workflow attempt, archive SHA-256 and the signed SPDX 2.3 contents. Save the resulting archive and SBOM hashes with the release evidence. Measure the files again before a separate upload or installation.

On December 6, 2026, the CLI verified the previously downloaded artifact `15681762932` from attempt 1 using a disposable synthetic selection. It reproduced the archive hash above and measured the SPDX file at `1a753429ef48544b1f2b99c7ed49180926eccd671eae3a54dc4c6ed26d4c6139`. A copy with only the SPDX document name changed was rejected by the signed inventory check. [Original workflow attempt](https://github.com/joel-n6/NW-Agentic-Software-Factory/actions/runs/47027277796/attempts/1)

## Verify a manually reviewed build with the factory CLI

If the installed factory includes `release verify-archive`, identify the
numeric repository ID, reviewed source commit, and workflow attempt
independently. Retain the UTC source review time from before dispatch. GitHub
reports run creation to the second, so dispatch in a later UTC clock second
than the recorded review time; a run recorded in the same second is rejected.
Download the named artifact and extract it into a fresh directory. Run the
command with an authenticated GitHub CLI whose actual executable bytes you
have independently reviewed. Resolve any Homebrew symlink before pinning the
path and digest. A launcher script is rejected; pin the native `gh` executable
itself. The factory copies those bytes into a private executable
snapshot and never executes a later `PATH` match. The verifier ignores your
normal GitHub CLI configuration and uses `/bin/sleep` as a credential-free
process guardian; hosts without that executable receive `unknown` before
verification starts. It requires a temporary `GH_TOKEN` or
`GITHUB_TOKEN` environment value. Obtain a scoped token through a separately
trusted credential source before this step; do not run the mutable verifier
binary to retrieve it. Do not write the token to a file or paste it into the
command line. Select the signed factory executable by its reviewed absolute
path and digest before running it. Set `receipt_root` to an existing,
owner-only evidence directory on a trusted local volume; verify its owner and
permissions before this command.
On macOS, the factory clears inherited ACLs on each empty private staging
directory before copying the reviewed executable or candidate bytes. If it
cannot establish owner-only staging, verification returns `unknown`.

This command trusts the reviewed native `gh` executable. Its process-group
cleanup does not contain a helper that deliberately starts in another group.
Use a short-lived token limited to this verification and revoke it or let it
expire after the command. If you cannot trust the pinned executable's process
behavior, use the manual GitHub CLI procedure below and do not use a factory
verification receipt. See [ADR-0021](adr/0021-trusted-release-verifier.md).

```sh
gh_binary="$(realpath "$(command -v gh)")"
gh_sha256="$(shasum -a 256 "$gh_binary" | cut -d ' ' -f 1)"
# Independently review and retain gh_binary and gh_sha256 before verification.
receipt_dir="$(mktemp -d "$receipt_root/verify-archive.XXXXXX")" || exit 1
"$factory_binary" release verify-archive --repo "$repository" --repo-id "$repository_id" \
  --source-revision "$revision" --reviewed-at "$reviewed_at" \
  --run-id "$run_id" --attempt "$attempt" --download-dir "$candidate_dir" \
  --gh-binary "$gh_binary" --gh-sha256 "$gh_sha256" > "$receipt_dir/pending.json" &&
mv "$receipt_dir/pending.json" "$receipt_dir/verified-archive.json"
```

Use `verified-archive.json` only if the command exited zero and the move
succeeded. A parseable `pending.json` from an interrupted or failed command
is not a verification receipt. Retain the final file with the reviewed
factory and GitHub CLI digests and the workflow attempt.

The factory checks that `main` is currently protected and is the default
branch. It observes the pinned workflow attempt and its unique named artifact,
verifies both signatures against one private archive snapshot, and checks the
public metadata again. The receipt binds the local archive and inventory
digests and the reviewed GitHub CLI digest to the signed attempt. To establish which ZIP carried those files,
retain GitHub's separate artifact download record. Measure the files again
before using them for a separately approved installation or release.
The CLI fetches at most eight matching attestations per predicate before
filtering for the selected workflow attempt. If that bounded search cannot
confirm the attempt, the result is `unknown`; review the run manually rather
than treating a different attempt as proof.
An attestation response above the verifier's output limit is also `unknown`;
verify the selected run manually instead of retrying the same oversized response.

If verification is interrupted by `SIGINT`, `SIGTERM`, or terminal hangup
(`SIGHUP`), the factory waits briefly for the verifier and its private staging
cleanup. An `unknown` result reporting failed or
unconfirmed staging cleanup means no receipt is usable. After the factory process has
exited (or after a reboot if disk I/O was stalled), inspect the owner and
contents of `/tmp/factory-gh-verify-*` and
`/tmp/factory-candidate-verify-*`. Remove only directories owned by the
account that ran the verification and created by this command. These
directories contain private copies of the reviewed GitHub CLI and downloaded
candidate inputs; do not treat them as a new source of release evidence.
On hosts that retain a killed helper as a zombie, group shutdown may remain
`unknown` even though the helper cannot use the token. Wait for the host to
reap it and repeat verification; do not turn an uncertain result into a receipt.

## Verify with GitHub CLI

For a completed successful run, set `revision` to the independently reviewed
commit and `run_id` to its GitHub Actions run ID. Use the build artifact name
shown in the run, including its attempt suffix. Run each command successfully
before proceeding in a new directory.

```sh
set -eu
repo=joel-n6/NW-Agentic-Software-Factory
archive=nw-agentic-software-factory-darwin-arm64.tar.gz
attempt=1 # Set this to the reviewed run attempt.
artifact="release-candidate-darwin-arm64-$attempt"
workflow="$repo/.github/workflows/release-candidate.yml"
invocation="https://github.com/$repo/actions/runs/$run_id/attempts/$attempt"

gh run view "$run_id" --attempt "$attempt" --repo "$repo" --json event,headSha,status,conclusion \
  | jq -e --arg revision "$revision" \
    '.event == "workflow_dispatch" and .headSha == $revision and .status == "completed" and .conclusion == "success"'
gh run download "$run_id" --repo "$repo" --name "$artifact"
shasum -a 256 "$archive" | cmp - "$archive.sha256"

gh attestation verify "$archive" --repo "$repo" --signer-workflow "$workflow" \
  --source-ref refs/heads/main --source-digest "$revision" --signer-digest "$revision" \
  --deny-self-hosted-runners --predicate-type https://slsa.dev/provenance/v1 \
  --format json > verified-provenance.json
jq -e --arg run "$invocation" 'any(.[].verificationResult;
  .signature.certificate.runInvocationURI == $run and
  .statement.predicate.runDetails.metadata.invocationId == $run)' verified-provenance.json
gh attestation verify "$archive" --repo "$repo" --signer-workflow "$workflow" \
  --source-ref refs/heads/main --source-digest "$revision" --signer-digest "$revision" \
  --deny-self-hosted-runners --predicate-type https://spdx.dev/Document/v2.3 \
  --format json > verified-sbom.json
jq -e --arg run "$invocation" --slurpfile downloaded "$archive.spdx.json" \
  'any(.[].verificationResult; .signature.certificate.runInvocationURI == $run
     and .statement.predicate == $downloaded[0])' verified-sbom.json
```

Require both verification commands and the SBOM comparison to pass before
using the archive. Account for the run artifact's 14-day retention when
keeping candidate evidence. A local archive or checksum is useful for
reproduction, while the signed attestations come from the hosted workflow.
[GitHub attestation verification](https://docs.github.com/en/actions/how-tos/secure-your-work/use-artifact-attestations/use-artifact-attestations) ·
[GitHub CLI verification flags](https://cli.github.com/manual/gh_attestation_verify)
