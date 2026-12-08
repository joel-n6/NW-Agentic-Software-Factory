# Verifying a release candidate

The [manual candidate workflow](../.github/workflows/release-candidate.yml)
packages the macOS arm64 host binaries from a reviewed commit at the tip of
protected `main`. It uses an unprivileged GitHub-hosted builder and a separate
GitHub-hosted signer with no checkout. Before upload, the builder exercises an
installation from the archive with a pinned Temporal CLI and two disposable
repositories. The signer verifies the archive and SPDX file after downloading the build artifact by ID from the same run. It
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

## Signed candidate at `5c0e68a`

GitHub Actions built and attested macOS arm64 binaries from protected revision
`5c0e68adadf728beb3c4ca311dad4a8aef415e94e3f204037a1ed7a4a63b0a4d`.
The archive SHA-256 is
`00925d11b1794f1fd2deefa7b33f49bcee70da81bcbe4e9fe04c5ac9e68bc095`.
An operator reported verifying both attestations against that hosted attempt
and matching the signed SPDX inventory to all five downloaded binary hashes.
The public record links the signed workflow but does not retain the operator's
verification transcript. During the hosted artifact's 14-day retention,
another reviewer can download [artifact `16127916019`](https://github.com/joel-n6/NW-Agentic-Software-Factory/actions/runs/47969935272/artifacts/16127916019)
and repeat those checks: verify the archive and SPDX attestations, then
compare each extracted binary's SHA-256 with its entry in the verified SPDX
inventory. Without a retained copy after expiry, the original
verification remains operator-reported rather than durably reviewable.
An operator observed a byte-for-byte
match with an independent local build, but its source, inputs and digest record
are not retained here, so that match is not independently reviewable. The hosted
clean
install passed its two-repository smoke test. [Build and attestations](https://github.com/joel-n6/NW-Agentic-Software-Factory/actions/runs/47969935272/attempts/1)

The following rows are historical operator observations. Except where a
redacted per-drill executable inventory and result are linked, they do not
independently qualify the signed `5c0e68a` build. The uninstall, native-harness
and pre-run preview reports lack that retained per-drill binding; their linked
procedures explain the behavior but are not result records.

| Local observation | Observed scope and evidence limit |
| --- | --- |
| Uninstall, reinstall, and recovery | Parking a stopped, self-contained SQLite evaluation removed its two launchers from their installed paths. A fresh install at the same path created a different installation ID and completed tasks in two projects. Restoring the parked evaluation recovered the original installation ID, both exact successful runs, both Git common directory identities, and test review files stored inside the evaluation; external review files remained in place and unchanged. [Uninstall and recovery procedure](distribution.md#uninstall-and-keep-your-data) |
| Installed repository isolation | Source-built executables from the same protected revision passed the installed synthetic delivery test both within one project and across two projects. A single installation used colliding task IDs across two repositories. Both produced independently restorable Git bundles and refused the other repository's verifier and review evidence. The fixture used one Temporal installation and did not publish to GitHub. [Paired delivery procedure](delivery-fixture.md#reproduce-repository-isolation) |
| PostgreSQL cold recovery | On December 8, a private copy of the attested CLI and daemon restored the original synthetic admissions for two repositories in one project without pollers. Their file hashes matched the attested inventory before and after the drill. An older snapshot returned missing lineage for both, and each rejected the other repository's checkpoint and receipt. In a separate two-project drill the installed signed CLI and daemon, worker and spend authorizer matched the attested SPDX inventory. They restored both project stores, resumed the original pending review, left the completed peer unchanged and retained both reservations and four worker receipts. Only handoff and evidence writing ran again. [Admission receipt](evidence/5c0e68a-postgres-admission.json) · [Pending-review receipt](evidence/5c0e68a-postgres-pending-review.json) · [Recovery procedure](postgres-recovery.md#rehearse-an-installed-delivery-waiting-for-owner-review) |
| Installed upgrade and rollback | The attested `e7b3757b` and `5c0e68a` CLI/daemon pairs completed the generation transition in a disposable two-project installation. Both transitions preserved existing histories and evidence, and new synthetic tasks completed after each switch. In a separate native-verifier drill, `5c0e68a` refused to serve an enrollment pinned to the older verifier recipe. Rollback restored service for that enrollment without changing its history, evidence or configuration. Keep native enrollments on a release that can serve their recipe. [Earlier attested build](https://github.com/joel-n6/NW-Agentic-Software-Factory/actions/runs/47556153513/attempts/1) · [Generation procedure](fixture.md#switch-the-installed-release) |
| Installed owner-socket recovery | A fresh installation of the signed CLI and daemon plus the matching packaged worker exercised two repositories with colliding local IDs in one project. The owner socket refused foreign manifest and run requests. Graceful shutdown and a daemon crash preserved the original worker invocation; reconciliation recovered it, and exact cancellation left the peer running. The retained receipt includes the driver setup changes and the test output. [Owner-socket receipt](evidence/5c0e68a-owner-socket.json) |
| Installed clarification and redacted export | The signed build rejected approval before clarification, accepted a reply tied to the verified candidate, and exported the reviewed handoff after one repair. Independent bundle restoration and cold readback matched. The enrolled source and unenrolled peer remained unchanged. The run used synthetic responses. [Clarification and export receipt](evidence/5c0e68a-clarification-export.json) |
| Isolated worker recovery | Source-built tests at the same revision passed on the pinned Lima guest. They covered the operator flow, detached-child cleanup, a lost Temporal completion, and slot retention after a guest reboot. [Worker recovery procedure](worker-fixture.md#validation-and-remaining-qualification) |
| Factory test verification | The signed CLI and worker ran four operator-prepared versions of the factory's retry-configuration test on the isolated Lima guest. The corrected test passed; the base behavior, a partial correction, and an unconditional pass failed the independent checks. All four runs confirmed worker cleanup. The retained signed-drill record does not identify the target repository revision that supplied the test and native configuration, so this is an observational, credential-free rehearsal rather than an exact-target qualification. The earlier source-built exercise separately pins its target revision. [Factory test procedure](candidate-worktree.md#exercise-a-module-or-test-with-a-python-driver) |
| Native harnesses | Using the shipped factory and worker binaries with synthetic loopback responses, Codex 0.173.0 passed profile rollout and rollback. Claude Code 2.1.332 ran both reviewed skills in one project while a peer run was canceled. [Harness procedures](native-profiles.md) |
| Pre-run preview | The signed CLI showed the saved quote for the exact waiting builder, reported a missing quote and refused foreign request and approval records. It inspected no dispatch readiness, wrote no launch plan, and contacted no provider. The preview left synthetic spending reservations unchanged. [Preview procedure](managed-launch.md#inspect-the-next-delivery-before-authorizing-it) |

The recovery receipts link the signed build, binary digests, and synthetic
workflow identities to the tested restore paths. To recompute each recovery
stdout hash, serialize its nested `drill` object in the retained key order
with Python `json.dumps(drill, indent=2)` and append a newline, as the probe
prints it. An earlier standalone
completed-delivery report lacks a retained seed revision and CLI binding.
The generation-switch row also lacks a retained per-drill inventory and
remains a provisional operator observation. The [earlier signed recovery record](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/43#issuecomment-7386910546)
covers a different candidate.

This is a workflow artifact for evaluation. Standalone alpha qualification
still requires a live task from a pinned installation, the remaining
GitHub publication evidence, and the measured manual comparison. The
[hosted two-account check](https://github.com/joel-n6/NW-Agentic-Software-Factory/actions/runs/47969935272/job/147153175227)
verified owner socket isolation for this archive: the second account received
`EACCES` at both project sockets while owner readback was unchanged. The
pending-review receipt covers continuation of the original review after cold
restore. The owner-socket receipt covers restart, reconciliation and
cancellation. The clarification and export receipt covers a synthetic owner
reply and verified handoff. Real
factory self-development and activation of the resulting artifact gate
Cruuvo adoption separately. [Alpha tracker](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/43) · [Factory-first requirements](repository-isolation.md#proving-order)

## Verify an archive

A public fork can run the workflow on its own protected default `main` after
enabling Actions for that fork. Its attestations identify the fork and its
workflow. The GitHub CLI example below accepts only the canonical
repository and signer. To verify a fork's candidate, independently review and
pin the fork's exact repository, workflow, and source revision before using
the same verification procedure with those identities.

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
verification receipt. See [ADR-0019](adr/0019-trusted-release-verifier.md).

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
