import json
from pathlib import Path
import runpy
import unittest

ROOT = Path(__file__).resolve().parents[1]
CHECK = runpy.run_path(str(ROOT / "scripts/check-review-journey.py"))
MAP = json.loads((ROOT / "docs/review-journey.json").read_text())


class ReviewJourneyTest(unittest.TestCase):
    def test_exact_results_required(self):
        self.assertTrue(MAP["positive"] and MAP["negative"])
        cases = MAP["positive"] + MAP["negative"]
        events = [dict(Package=CHECK["PACKAGE"], Test=name, Action="pass") for name in cases]
        verify = CHECK["verify"]
        verify(cases, events)
        for change in (dict(Test="renamed"), dict(Package="another/controller"),
                       dict(Action="skip"), dict(Action="fail")):
            with self.subTest(change=change), self.assertRaises(ValueError):
                verify(cases, [*events[:-1], dict(events[-1], **change)])
        for invalid in (events[:-1], events + events[:1]):
            with self.assertRaises(ValueError):
                verify(cases, invalid)

    def test_duplicate_journey_case(self):
        cases = MAP["positive"] + MAP["negative"]
        events = [dict(Package=CHECK["PACKAGE"], Test=name, Action="pass") for name in cases]
        verify = CHECK["verify"]
        verify(cases, events)
        with self.assertRaises(ValueError):
            verify(cases + [cases[0]], events)
