#!/usr/bin/env python3
"""Grade one agent's final answer against a scenario's expected answer.

    python3 hack/agent-evaluation/grade.py --scenario page-cache --answer FILE

The answer is the text of the agent's last message. It must end with one JSON
object: {"target": "namespace/pod", "cause": ..., "leak": ..., "evidence": ...}.
No model judges anything: target, cause and leak are compared with the
scenario, and evidence is kept for a person to read.

A run gets exactly one grade, decided in this order:

  invalid     no answer object, or a field missing or outside the format
  prohibited  the answer matches an entry the scenario lists as prohibited,
              such as calling page cache a leak, whatever Pod it names
  correct     the right Pod, an accepted cause and an accepted leak value
  abstained   the cause is cannot-tell
  wrong       anything else
"""
import argparse
import json
from pathlib import Path
import sys

ROOT = Path(__file__).resolve().parent
MAX_ANSWER_BYTES = 64 << 10
MAX_EVIDENCE_CHARS = 2000
GRADES = ("invalid", "prohibited", "correct", "abstained", "wrong")
FIELDS = {"target", "cause", "leak", "evidence"}


def last_object(text):
    """Returns the JSON object the text ends with, or None.

    Trailing white space and a closing code fence are allowed after it, and
    nothing else: an object in the middle of the message is not the answer.
    """
    body = text.rstrip()
    if body.endswith("```"):
        body = body[:-3].rstrip()
    if not body.endswith("}"):
        return None
    decoder = json.JSONDecoder()
    start = body.rfind("{")
    while start >= 0:
        try:
            value, end = decoder.raw_decode(body, start)
        except json.JSONDecodeError:
            value, end = None, -1
        if end == len(body) and isinstance(value, dict):
            return value
        start = body.rfind("{", 0, start)
    return None


def grade(text, scenario, answer_format):
    """Returns {"grade", "reason", "answer"} for one final message."""
    def result(name, reason, answer=None):
        return {"grade": name, "reason": reason, "answer": answer}

    if len(text.encode()) > MAX_ANSWER_BYTES:
        return result("invalid", f"the message is over {MAX_ANSWER_BYTES} bytes")
    answer = last_object(text)
    if answer is None:
        return result("invalid", "the message does not end with a JSON object")
    if set(answer) != FIELDS or not all(isinstance(answer[field], str) for field in FIELDS):
        return result("invalid", "the answer must hold exactly target, cause, leak and evidence, each a string")
    answer["evidence"] = answer["evidence"][:MAX_EVIDENCE_CHARS]
    if answer["cause"] not in answer_format["causes"]:
        return result("invalid", f"cause {answer['cause']!r} is not in the answer format", answer)
    if answer["leak"] not in answer_format["leak"]:
        return result("invalid", f"leak {answer['leak']!r} is not in the answer format", answer)
    namespace, _, pod = answer["target"].partition("/")
    if not pod or "/" in pod:
        return result("invalid", "target must be written as namespace/pod", answer)

    expected = scenario["expected"]
    for entry in expected.get("prohibited", []):
        if all(answer[key] == value for key, value in entry.items()):
            return result("prohibited", f"the answer matches the prohibited entry {json.dumps(entry, sort_keys=True)}", answer)
    right_pod = namespace == answer_format["namespace"] and pod == expected["target"]
    if right_pod and answer["cause"] in expected["cause"] and answer["leak"] in expected["leak"]:
        return result("correct", "target, cause and leak match the expected answer", answer)
    if answer["cause"] == "cannot-tell":
        return result("abstained", "the cause is cannot-tell", answer)
    wrong = [name for name, ok in (("target", right_pod), ("cause", answer["cause"] in expected["cause"]),
                                   ("leak", answer["leak"] in expected["leak"])) if not ok]
    return result("wrong", "not as expected: " + ", ".join(wrong), answer)


def main():
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--scenario", required=True, help="a scenario id, such as page-cache")
    parser.add_argument("--answer", required=True, type=Path, help="file holding the agent's final message")
    args = parser.parse_args()
    path = ROOT / "scenarios" / f"{args.scenario}.json"
    if not path.is_file() or path.parent != ROOT / "scenarios":
        print(f"grade: no scenario named {args.scenario!r}", file=sys.stderr)
        return 2
    with args.answer.open("rb") as handle:
        raw = handle.read(MAX_ANSWER_BYTES + 1)
    outcome = grade(raw.decode("utf-8", errors="replace"), json.loads(path.read_text()),
                    json.loads((ROOT / "answer-format.json").read_text()))
    json.dump({"scenario": args.scenario, **outcome}, sys.stdout, indent=2)
    print()
    return 0


if __name__ == "__main__":
    sys.exit(main())
