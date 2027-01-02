"""Materialize the reviewed input independently of subsequent test additions."""
from pathlib import Path
import tempfile

ROOT = Path(__file__).resolve().parents[1]
BEFORE = (ROOT / "tests/fixtures/journey/before.py.txt").read_bytes()


def prepare(test, worker):
    tmp = tempfile.TemporaryDirectory()
    test.addCleanup(tmp.cleanup)
    root = Path(tmp.name).resolve()
    for name in worker["PINS"]:
        target = root / name
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_bytes(BEFORE if name == worker["TARGET"] else (ROOT / name).read_bytes())
    worker["sources"](root)
    return root
