# Contributing

Start with the [architecture](docs/architecture.md) and [implementation plan](docs/implementation-plan.md). The repository currently accepts design, research, and documentation contributions. Use a GitHub issue or a pull request to propose a change. Refer to a public issue or stable backlog key when one applies.

A design change should state the problem, how the proposal handles failure, and what evidence would support it. Separate planned, demonstrated, and released behavior. For architecture and backlog changes, update the linked documents together and keep issue keys stable. Cite original sources and identify versions where relevant.

Use a disposable public or synthetic fixture for demonstrations. Remove secrets, private repository details, and personal data from logs, screenshots, fixtures, and submissions. Describe expected and observed behavior and include reproduction notes a reviewer can run independently.

Keep actual enrollment files, task stores, credentials, target checkouts and raw run evidence outside the source tree. If local work needs files inside this checkout, use `.factory-local/`, which is ignored. The `.gitignore` also excludes known runtime directories and local harness authentication/history while keeping public source, skills and instructions visible. Use placeholder-only `.env.example` files. Credential file patterns can also match synthetic fixtures; when a test needs one, review its contents and add a narrowly scoped ignore exception. An ignored location is a Git convenience, not access control or secret storage.

Before publishing, inspect the staged file list and diff. Never force-add local/private material. Ignore rules do not remove tracked files, Git history, commit author metadata, PR text, issues, releases or CI logs. Handle existing sensitive exposure through [the security procedure](SECURITY.md); do not rewrite shared history as a routine cleanup. See [Git's ignore rules](https://git-scm.com/docs/gitignore).

Follow the [engineering practices](docs/engineering.md) and [repository boundaries](docs/repository-structure.md). Use the [ADR process](docs/adr/README.md) for consequential design choices; ordinary fixes do not need a decision record.

Use Python 3.9 or later. Before opening a pull request, run `make check` and `git diff --check`. Without Make, run `python3 scripts/check_docs.py` and `python3 -m unittest discover -s tests -p 'test_*.py'`. State what changed, what you ran, and what remains unverified. By submitting a contribution for inclusion, you offer it under the [Apache License 2.0](LICENSE) unless you expressly state otherwise under that license.

Follow the [Code of Conduct](CODE_OF_CONDUCT.md). Use the [private reporting procedure](SECURITY.md) for security concerns.

Changes to `main` go through a pull request with the required GitHub checks and resolved review conversations. The current solo-maintainer configuration does not require an approval from a second GitHub account. Independent review still follows the engineering practices, and F27 requires an eligible independent human reviewer before factory self-development. See [GitHub checks and repository settings](docs/github-features.md) for active protections and their limits.
