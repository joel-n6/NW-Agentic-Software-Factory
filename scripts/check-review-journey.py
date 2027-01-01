"""Run the interrupted-publication journey against synthetic controller fixtures."""
import json
from pathlib import Path
import subprocess
import sys

ROOT = Path(__file__).resolve().parents[1]
PACKAGE = "github.com/joel-n6/NW-Agentic-Software-Factory/internal/control"


def verify(cases, events):
    if not cases or len(set(cases)) != len(cases):
        raise ValueError("empty or duplicate journey cases")
    missing = set(cases)
    for event in events:
        name = event.get("Test")
        if event.get("Package") != PACKAGE or name not in cases:
            continue
        if event["Action"] in ("fail", "skip"):
            raise ValueError(f"{name} did not pass")
        if event["Action"] == "pass":
            if name not in missing:
                raise ValueError(f"duplicate result for {name}")
            missing.remove(name)
    if missing:
        raise ValueError("missing journey evidence: " + ", ".join(sorted(missing)))


def main():
    journey = json.loads((ROOT / "docs/review-journey.json").read_text())
    cases = journey["positive"] + journey["negative"]
    run = subprocess.run(
        ["go", "test", "-json", "-count=1", "-run",
         "^(TestTrialSigningReadiness|TestControlledTrialPublication|TestTrialPublicationCrash)$",
         "./internal/control"], cwd=ROOT, stdout=subprocess.PIPE, text=True)
    events = [json.loads(line) for line in run.stdout.splitlines()]
    if run.returncode:
        for event in events:
            if event.get("Action") == "output":
                print(event["Output"], end="", file=sys.stderr)
        return run.returncode
    verify(cases, events)
    print(json.dumps({"journey": journey["id"], "fixture": journey["fixture"],
                      "passed": cases, "live_qualification": False}))
    return 0


if __name__ == "__main__":
    sys.exit(main())
