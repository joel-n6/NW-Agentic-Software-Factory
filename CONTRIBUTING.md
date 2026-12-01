# Contributing

Start with the [architecture](docs/architecture.md) and [implementation plan](docs/implementation-plan.md). The repository currently accepts design, research, and documentation contributions. Use a GitHub issue or a pull request to propose a change. Refer to a public issue or stable backlog key when one applies.

A design change should state the problem, how the proposal handles failure, and what evidence would support it. Separate planned, demonstrated, and released behavior. For architecture and backlog changes, update the linked documents together and keep issue keys stable. Cite original sources and identify versions where relevant.

Use a disposable public or synthetic fixture for demonstrations. Remove secrets, private repository details, and personal data from logs, screenshots, fixtures, and submissions. Describe expected and observed behavior and include reproduction notes a reviewer can run independently.

Follow the [engineering practices](docs/engineering.md) and [repository boundaries](docs/repository-structure.md). Use the [ADR process](docs/adr/README.md) for consequential design choices; ordinary fixes do not need a decision record.

Use Python 3.9 or later. Before opening a pull request, run `make check` and `git diff --check`. Without Make, run `python3 scripts/check_docs.py` and `python3 -m unittest discover -s tests -p 'test_*.py'`. State what changed, what you ran, and what remains unverified. By submitting a contribution for inclusion, you offer it under the [Apache License 2.0](LICENSE) unless you expressly state otherwise under that license.

Follow the [Code of Conduct](CODE_OF_CONDUCT.md). Use the [private reporting procedure](SECURITY.md) for security concerns.
