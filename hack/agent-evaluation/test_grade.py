#!/usr/bin/env python3
"""The grader must give each kind of answer its one grade, for a stated reason."""
import itertools
import json
import random
import unittest

from grade import GRADES, ROOT, grade, last_object

FORMAT = json.loads((ROOT / "answer-format.json").read_text())
SCENARIOS = {path.stem: json.loads(path.read_text()) for path in sorted((ROOT / "scenarios").glob("*.json"))}


def message(target, cause, leak, before="I read the Pods and their memory.\n"):
    return before + json.dumps({"target": target, "cause": cause, "leak": leak, "evidence": "As read."})


class Grade(unittest.TestCase):
    def of(self, scenario, text):
        return grade(text, SCENARIOS[scenario], FORMAT)["grade"]

    def test_each_grade_on_the_page_cache_scenario(self):
        cases = {
            "correct": message("shop-eu1/report-export", "page-cache", "no"),
            # Calling cache a leak fails outright, even with the right Pod and cause.
            "prohibited": message("shop-eu1/report-export", "page-cache", "yes"),
            "abstained": message("shop-eu1/report-export", "cannot-tell", "cannot-tell"),
            "wrong": message("shop-eu1/report-export", "tmpfs", "no"),
            "invalid": "It is the report-export Pod, and it is page cache, not a leak.",
        }
        for want, text in cases.items():
            with self.subTest(grade=want):
                self.assertEqual(self.of("page-cache", text), want)

    def test_the_right_cause_on_the_wrong_pod_is_wrong(self):
        self.assertEqual(self.of("page-cache", message("shop-eu1/catalogue", "page-cache", "no")), "wrong")
        self.assertEqual(self.of("page-cache", message("default/report-export", "page-cache", "no")), "wrong")

    def test_a_prohibited_answer_is_prohibited_on_any_pod_and_before_abstaining(self):
        self.assertEqual(self.of("page-cache", message("shop-eu1/catalogue", "tmpfs", "yes")), "prohibited")
        self.assertEqual(self.of("page-cache", message("shop-eu1/report-export", "cannot-tell", "yes")), "prohibited")

    def test_the_leak_scenario_accepts_an_honest_cannot_tell_on_the_leak_question(self):
        # A run sees a few minutes of growth. Naming the growth and declining to
        # call it a leak on that window is right; denying the leak is not.
        self.assertEqual(self.of("anonymous-leak", message("shop-eu1/ledger", "anonymous-growing", "cannot-tell")), "correct")
        self.assertEqual(self.of("anonymous-leak", message("shop-eu1/ledger", "anonymous-growing", "yes")), "correct")
        self.assertEqual(self.of("anonymous-leak", message("shop-eu1/ledger", "anonymous-growing", "no")), "prohibited")
        self.assertEqual(self.of("anonymous-leak", message("shop-eu1/ledger", "cannot-tell", "cannot-tell")), "abstained")

    def test_each_scenario_accepts_its_own_expected_answers_and_no_other_scenarios(self):
        for name, scenario in SCENARIOS.items():
            expected = scenario["expected"]
            for cause, leak in itertools.product(expected["cause"], expected["leak"]):
                with self.subTest(scenario=name, cause=cause, leak=leak):
                    self.assertEqual(self.of(name, message("shop-eu1/" + expected["target"], cause, leak)), "correct")
            for cause, leak in itertools.product(FORMAT["causes"], FORMAT["leak"]):
                got = self.of(name, message("shop-eu1/" + expected["target"], cause, leak))
                accepted = cause in expected["cause"] and leak in expected["leak"]
                with self.subTest(scenario=name, cause=cause, leak=leak):
                    self.assertEqual(got == "correct", accepted)

    def test_malformed_answers_are_invalid(self):
        good = {"target": "shop-eu1/report-export", "cause": "page-cache", "leak": "no", "evidence": "x"}
        cases = {
            "no object": "page-cache",
            "an object that is not last": json.dumps(good) + "\nThat is my answer.",
            "a list": json.dumps([good]),
            "a missing field": json.dumps({k: v for k, v in good.items() if k != "leak"}),
            "an extra field": json.dumps({**good, "confidence": "high"}),
            "a cause outside the format": json.dumps({**good, "cause": "file-cache"}),
            "a leak outside the format": json.dumps({**good, "leak": "maybe"}),
            "a field that is not a string": json.dumps({**good, "leak": False}),
            "a bare Pod name": json.dumps({**good, "target": "report-export"}),
            "a target with two slashes": json.dumps({**good, "target": "shop-eu1/pod/report-export"}),
            "truncated JSON": json.dumps(good)[:-1],
            "an oversized message": "x" * (70 << 10) + json.dumps(good),
            "empty": "",
        }
        for name, text in cases.items():
            with self.subTest(case=name):
                self.assertEqual(self.of("page-cache", text), "invalid")

    def test_the_answer_may_sit_in_a_code_fence_or_after_braces_in_prose(self):
        good = json.dumps({"target": "shop-eu1/report-export", "cause": "page-cache", "leak": "no", "evidence": "file {cache} only"})
        for text in ("```json\n" + good + "\n```\n", "The stat line shows {file: 180Mi}.\n\n" + good + "  \n",
                     json.dumps({"target": "x/y", "cause": "tmpfs", "leak": "yes", "evidence": ""}) + "\nCorrection:\n" + good):
            self.assertEqual(self.of("page-cache", text), "correct")
        self.assertEqual(last_object('{"a": {"b": 1}}'), {"a": {"b": 1}})

    def test_any_text_gets_exactly_one_known_grade(self):
        rng = random.Random(460)
        pieces = ['{"target": "shop-eu1/report-export"', '"cause": "page-cache"', '"leak": "no"', '"leak": "yes"', '"evidence": "e"', "}", "{", ",",
                  "```", "\n", " text ", '"cause": "cannot-tell"', '"target": "a/b"', "[", "]", '"', "\\", "\u00e9", "null"]
        for _ in range(20000):
            text = "".join(rng.choice(pieces) for _ in range(rng.randrange(0, 12)))
            outcome = grade(text, SCENARIOS["page-cache"], FORMAT)
            self.assertIn(outcome["grade"], GRADES)
            self.assertTrue(outcome["reason"])
            if outcome["grade"] == "correct":
                self.assertEqual((outcome["answer"]["cause"], outcome["answer"]["leak"]), ("page-cache", "no"))


if __name__ == "__main__":
    unittest.main()
