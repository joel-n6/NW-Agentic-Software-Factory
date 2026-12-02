# Prepare a local candidate checkout

Use the credential-free candidate command to exercise writable Git storage for one authorized launch. It reads an operator-reviewed enrollment and a matching launch reference, checks the full enrolled commit ID, then prepares a detached checkout in a fresh private attempt directory. Both commands work offline and use the existing enrollment contract.

The checkout gets an independent Git repository containing the objects reachable from the exact enrolled base. The command initializes its own metadata and copies Git objects through a bounded local pack. It leaves the source and peer checkouts alone. The fixture accepts SHA-1 and SHA-256 trees containing regular files. It refuses symlink and gitlink entries. The pack and expanded tree each have a 64 MiB ceiling and the Git work is time-bounded.

## Try a disposable repository pair

Build the factory binary and generate the existing two-repository fixture. Use a new owner-only directory outside Git worktrees.

```bash
mkdir -p .factory-local/bin
go build -o .factory-local/bin/factory ./cmd/factory
factory="$PWD/.factory-local/bin/factory"
lab=$(mktemp -d)
mkdir -m 700 "$lab/attempts"
"$factory" fixture --dir "$lab/pair" --object-format sha256 --project-mode shared
python3 - "$lab" <<'PY'
import json
from pathlib import Path
import sys

root = Path(sys.argv[1])
for suffix in ("a", "b"):
    enrollment = json.loads((root / "pair" / f"enrollment-{suffix}.json").read_text())
    ref = {
        "scope": enrollment["scope"],
        "run": {"workflow_id": "local-candidate", "run_id": "synthetic-run"},
        "step_id": "builder", "attempt_id": "attempt-1", "launch_id": "launch-1",
    }
    (root / f"ref-{suffix}.json").write_text(json.dumps(ref))
PY
for suffix in a b; do
  "$factory" candidate prepare --root "$lab/attempts" \
    --enrollment "$lab/pair/enrollment-$suffix.json" --ref "$lab/ref-$suffix.json" \
    > "$lab/prepared-$suffix.json"
done
```

The two attempts reuse the same local run, step, attempt, and launch IDs. Their repository scopes select independent worktrees. Make and commit a benign change in the first candidate as the trusted operator.

```bash
worktree=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["worktree"])' "$lab/prepared-a.json")
printf 'Local candidate change\n' > "$worktree/candidate.txt"
git -C "$worktree" add candidate.txt
git -C "$worktree" -c user.name=Fixture -c user.email=fixture@example.invalid \
  -c core.hooksPath=/dev/null commit -m 'Exercise local candidate storage'
"$factory" candidate inspect --root "$lab/attempts" \
  --enrollment "$lab/pair/enrollment-a.json" --ref "$lab/ref-a.json"
```

Inspect reports the enrollment and launch binding, committed candidate ID, and Git tree ID. It requires matching metadata layout and a commit descended from the original base. It refuses staged or unstaged changes and nonignored untracked files. Ignored files are outside this readback, which identifies only the committed tree.

Repeating preparation with the exact enrollment and launch returns the original path, base commit, and base tree. It preserves local edits and works after enrollment expiry. To read the current committed candidate, use inspect. A different enrollment for the same launch conflicts. An interrupted preparation stays reserved as unconfirmed for operator reconciliation.

This exercise qualifies local preparation and trusted manual edits. A future builder still needs the worker-side mount and process controls that grant writes only to that candidate. Candidate bundle publication, worker isolation, and evaluation of untrusted code remain separate acceptance work.
