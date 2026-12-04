.PHONY: check check-go check-go-deps check-integration check-profile-rollout
check:
	python3 scripts/check_docs.py
	python3 -m unittest discover -s tests -p 'test_*.py'

check-go:
	@unformatted="$$(gofmt -l cmd internal test)" && if [ -n "$$unformatted" ]; then \
		printf 'Run gofmt on:\n%s\n' "$$unformatted" >&2; exit 1; \
	fi
	go mod tidy -diff
	go mod verify
	python3 scripts/check_go_boundaries.py
	@for script in scripts/worker-lab.sh internal/adapters/lima/guest.sh internal/adapters/lima/native.sh internal/adapters/lima/claude.sh internal/adapters/lima/claude_review.sh scripts/check-native-profile.sh scripts/install-lab-codex.sh scripts/install-lab-claude.sh; do \
		bash -n "$$script" || exit 1; \
	done
	python3 -m py_compile internal/adapters/lima/native.py internal/adapters/lima/claude.py internal/adapters/lima/claude_review.py scripts/check-claude-worker.py scripts/check-claude-reviewer.py internal/adapters/lima/check.py internal/adapters/lima/check_cli.py internal/adapters/lima/check_cli_v2.py scripts/check-native-profile-fixture.py \
		scripts/check-native-profile-guest.py scripts/check-worker-candidate-fixture.py \
		scripts/check-model-gateway.py scripts/check-supervised-gateway.py scripts/check-candidate-verifier.py scripts/check-delivery-fixture.py
	go vet ./...
	go test -race ./...

check-go-deps:
	go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 ./...
	go run github.com/google/go-licenses/v2@v2.0.1 check --include_tests --allowed_licenses=Apache-2.0,BSD-2-Clause,BSD-3-Clause,ISC,MIT ./...

check-integration:
	go test -tags integration -count=1 -timeout 180s -skip '^(TestColdDraftRepairRestore|TestInstalledReleaseGeneration)$$' -v ./test/integration/...
	go test -tags integration -count=1 -timeout 150s -run '^TestColdDraftRepairRestore$$' -v ./test/integration
	go test -tags integration -count=1 -timeout 150s -run '^TestInstalledReleaseGeneration$$' -v ./test/integration

check-profile-rollout:
	@set -eu; \
		tmp="$$(mktemp -d)"; \
		trap 'rm -rf -- "$$tmp"' EXIT; \
		go build -o "$$tmp/" ./cmd/factory ./cmd/factory-worker; \
		python3 -I scripts/check-native-profile-fixture.py --rollout \
			"$$tmp/fixture" "$$tmp/factory" "$$tmp/factory-worker"; \
		python3 -I scripts/check-claude-reviewer.py --factory "$$tmp/factory" --out "$$tmp/claude-reviewer"
