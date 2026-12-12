# GitHub repository features and contribution controls

This public repository uses GitHub's free security, review and community features. These controls protect development of the factory; they do not qualify the planned factory runtime or authorize an agent to merge its own work.

## Main branch and pull requests

The `main` ruleset requires a pull request, passing trusted GitHub Actions checks, an up-to-date branch and resolved review conversations. It blocks branch deletion and force pushes and has no bypass actors. The [versioned ruleset](../.github/rulesets/main.json) records the intended configuration; editing it does not automatically change GitHub's active settings. Administrators follow the same contribution path; changing an administrative setting is not an ordinary merge procedure. Publish work on a topic branch, open a PR, inspect its exact candidate and checks, and merge through GitHub.

Require the observed `check`, `Dependency review`, `Go checks` and `Model gateway fixture` contexts after their setup PR succeeds. Bind them to the GitHub Actions integration. Do not add an unobserved, renamed or selectively skipped check to the ruleset: a missing required check can block every contribution. Workflow changes must keep the required contexts available for all PRs to `main`, including forks. Required checks and branch protection do not prove a workflow change is trustworthy; maintainers review it before merge.

The current solo-maintainer configuration requires zero GitHub approvals, because an author cannot approve their own PR. It still requires a PR, independent review under the engineering practices, passing checks and resolved conversations. F27 adds an eligible independent human reviewer and verifies the stronger protection before factory self-development. This initial setting does not pass F27. Use the [merge protection preflight](operator-console.md#check-merge-protection-before-self-development) to check live enforcement against the saved repository and review producers.

GitHub's auto-merge option is available for a maintainer to enable on a particular PR after review; it does not grant the factory unattended promotion authority. No bot is configured to approve or auto-merge updates. Merged topic branches are automatically removed. Published releases are immutable: assemble assets on a draft and review them before publication.

## Security and maintenance

| Feature | Configuration and scope |
| --- | --- |
| Secret scanning and push protection | Enabled for GitHub-supported provider patterns. These do not detect every secret or remove previously exposed material. |
| Private vulnerability reporting | Enabled through the repository's Security tab; [SECURITY.md](../SECURITY.md) links the private intake. |
| Dependency graph and Dependabot alerts | Enabled for Actions references and Go module manifests. After migration, the SHA-1 repository SBOM initially listed only the repository. The [Go submission on protected main](https://github.com/joel-n6/NW-Agentic-Software-Factory/actions/runs/48945237927/job/150539381113) succeeded at `cc2286424ae3513b374e14cede1465bde6b6bec7` on December 11, 2026. The subsequent GitHub SBOM contained 39 Go package references. The [archived managed Go dependency submission](https://github.com/joel-n6/NW-Agentic-Software-Factory-sha256/actions/runs/47656871400/job/146105220928) returned HTTP 204 on protected main at `1a805fb` on December 6, 2026. [Issue #2](https://github.com/joel-n6/NW-Agentic-Software-Factory/issues/2) retains earlier failures. This is separate from repository-run vulnerability and license checks. |
| Go snapshot submission | The repository workflow submits on protected `main` after manifest or workflow changes. Maintainers can also run it on `main`. This is an optional check. [The first successful run](https://github.com/joel-n6/NW-Agentic-Software-Factory-sha256/actions/runs/46808597681) submitted the snapshot for `92de82954acc591b32c3bc538894cd89f53181d6aef616303f24bab5820452c0`. A [later protected run](https://github.com/joel-n6/NW-Agentic-Software-Factory-sha256/actions/runs/46818273426) submitted the new OPA dependency, and verification found it in the GitHub SBOM. |
| Dependabot malware alerts | Enabled for supported package ecosystems. This is dependency metadata analysis, not arbitrary file malware scanning. |
| Dependabot security updates | Enabled. Review public update PRs through the same checks as other contributions. |
| Dependabot version updates | Weekly GitHub Actions and Go module updates, with up to three open PRs per ecosystem. Group minor/patch version updates; retain independent major updates. |
| Dependency review | PR workflow rejects newly introduced vulnerabilities of moderate or higher severity. Read-only token, no PR comment permissions. Existing dependency alerts remain separate from the PR-delta check. |
| CodeQL | Managed default setup, extended query suite, detected Go, Python and GitHub Actions, standard hosted runners. [Managed Go analysis](https://github.com/joel-n6/NW-Agentic-Software-Factory-sha256/actions/runs/46799904858) succeeded on protected main at `693ba7d` and uploaded without errors or warnings. Default setup does not scan fork PRs, so it is advisory rather than a universal required merge check. Revisit advanced setup when fork scanning is needed. |
| Copilot Autofix | Free CodeQL fix suggestions are available. Suggestions still need review and checks; agentic autofix is a separate, credit-consuming product. |
| GitHub Actions | Read-only token by default, Actions cannot create or approve PRs, full commit-SHA action references required, first-time contributor workflow approval, and standard hosted runners. Avoid privileged execution of fork code. |
| Documentation checks | Local links, ADR and backlog consistency, regression tests and Git whitespace checks. |
| Go checks | Pinned toolchain, formatting, module integrity, import boundaries, vet, race tests, vulnerability/license checks and real-server restart/replay integration tests. |
| Model gateway fixture | Standard hosted macOS arm64 runs the pinned gateway with synthetic upstreams. It verifies spend admission, native streaming, failure handling and restart. |

Security findings are visible in the [repository Security tab](https://github.com/joel-n6/NW-Agentic-Software-Factory/security). A successful workflow run does not mean every alert has been resolved. Keep raw evidence, provider credentials and private target configuration outside this repository.

## Community and resources

Codex Security Review is separately enabled for all new pull requests, independently triggered when a PR opens. Automatic reporting starts at High severity; manual review starts at Medium. This consumes the operator's Codex allowance or credits and may post findings publicly. It is advisory and does not replace the required checks or human review. See [OpenAI's security review guide](https://learn.chatgpt.com/docs/security/security-review). Later pushes need an explicit follow-up review unless the configured trigger changes.

Issues and PRs remain the actionable contribution surface; Discussions is enabled for questions and research. The issue chooser points security reports to private intake. README, Apache-2.0 license, contribution guide, conduct policy, security policy and PR/issue templates are maintained in Git. CODEOWNERS requests maintainer review without imposing an impossible self-approval gate. Projects and Wiki are available, while the versioned backlog and docs remain the canonical implementation plan and design.

GitHub Pages needs a deliberate docs-site publication; the research blog already has its own site. The [manual release candidate workflow](release-candidate-attestations.md) prepares a host archive and binds build provenance and an SPDX inventory to it. The first hosted candidate and both signatures passed independent verification against the protected source and exact workflow attempt. [Build and signing run](https://github.com/joel-n6/NW-Agentic-Software-Factory-sha256/actions/runs/47027277796/attempts/1) Packages and public release publication are separate. Standard public-repository Actions are free; larger runners and Codespaces beyond personal quotas can incur charges. No Codespace, paid runner, prebuild or subscription is created by this setup.

GitHub's paid generic secret patterns and validity checks are not enabled. Metered AI Scan, agentic autofix and Code Quality remain off. Copilot account grants have their own eligibility; a public repository does not automatically grant a paid Copilot plan. Merge queues are not available for this personally owned repository. Enabling every paid or mutually alternative toggle is not a prerequisite for a public project.

## Sources and verification

Reviewed 2026-12-01 against [GitHub's security feature comparison](https://github.com/security/plans), [CodeQL setup types](https://docs.github.com/en/code-security/concepts/code-scanning/setup-types), [malware alerts](https://docs.github.com/en/code-security/how-tos/secure-your-supply-chain/secure-your-dependencies/configure-malware-alerts), [rulesets](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/managing-rulesets/about-rulesets), [Actions billing](https://docs.github.com/en/actions/concepts/billing-and-usage) and [immutable releases](https://docs.github.com/en/code-security/concepts/supply-chain-security/immutable-releases).

Administrators should verify active repository settings after changes; checked-in YAML alone does not enable a GitHub ruleset. Verify the exact candidate's successful check names and application identity before changing required checks, and verify effective rules on `main` afterwards. Keep settings snapshots private when they contain account or installation details.
