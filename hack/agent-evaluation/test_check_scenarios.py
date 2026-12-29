#!/usr/bin/env python3
"""The scenario check must refuse each defect that would make a run unfair."""
import copy
import json
import unittest

from check_scenarios import ROOT, check_all, problems

FORMAT = json.loads((ROOT / "answer-format.json").read_text())
SOUND = json.loads((ROOT / "scenarios" / "page-cache.json").read_text())


def broken(change):
    scenario = copy.deepcopy(SOUND)
    change(scenario)
    return problems(scenario, FORMAT, "page-cache")


class ScenarioCheck(unittest.TestCase):
    def test_committed_scenarios_are_sound(self):
        found, count = check_all()
        self.assertEqual(found, [])
        self.assertGreaterEqual(count, 4)

    def test_each_defect_is_refused_and_named(self):
        cases = {
            "gives the answer away": lambda s: s["pods"][0].update(name="cache-warmer"),
            "the question contains": lambda s: s.update(question=s["question"] + " Is it a leak of tmpfs?"),
            "is not one of the scenario's Pods": lambda s: s["expected"].update(target="missing"),
            "is not in answer-format.json": lambda s: s["expected"].update(cause=["file-cache"]),
            "also accepts": lambda s: s["expected"].update(prohibited=[{"leak": "no"}]),
            "too easy to guess": lambda s: s.update(pods=s["pods"][:2]),
            "no ready condition": lambda s: s.update(ready=""),
            "must match the file name": lambda s: s.update(id="other"),
            "does not name the namespace": lambda s: s.update(question="Which Pod stands out?"),
            "it must be a whole number above zero": lambda s: s.update(growth={"minAnonBytes": 0, "withinSeconds": 60}),
            "no growth is stated": lambda s: s["expected"].update(cause=["anonymous-growing"]),
            "differs from the one every scenario asks": lambda s: s.update(question="One Pod in namespace shop-eu1 uses too much. Which?"),
            "contains 'throttl'": lambda s: s["pods"][0].update(name="throttled-worker"),
        }
        for text, change in cases.items():
            with self.subTest(defect=text):
                found = broken(change)
                self.assertTrue(any(text in line for line in found), found)


if __name__ == "__main__":
    unittest.main()
