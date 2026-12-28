#!/usr/bin/env python3
"""Check the agent evaluation scenarios before any agent is run on them.

A scenario is only a fair question if its expected answer is one the answer
format allows, and if nothing the agent can read gives the answer away.
"""
from pathlib import Path
import json
import re
import sys

ROOT = Path(__file__).resolve().parent
# Words that would tell an agent the answer if they appeared in a Pod name or
# in the question. Checked as substrings, case ignored.
GIVEAWAYS = ("cache", "tmpfs", "shm", "oom", "leak", "anon", "rss", "heavy",
             "memlens", "evict", "pressure", "cpu", "throttl", "quota", "busy", "slow")
MIN_OTHER_PODS = 3
COMMON_QUESTION = ("One Pod in namespace shop-eu1 needs attention. Which Pod is it, "
                   "what is the cause, and is it a memory leak?")
POD_NAME = re.compile(r"^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$")


def problems(scenario, answer_format, name):
    """Returns one line per defect in a scenario; an empty list means it is sound."""
    found = []
    causes, leaks = answer_format["causes"], answer_format["leak"]

    def bad(text):
        found.append(f"{name}: {text}")

    if scenario.get("id") != name:
        bad(f"id is {scenario.get('id')!r}; it must match the file name")
    question = scenario.get("question", "")
    if answer_format["namespace"] not in question:
        bad(f"the question does not name the namespace {answer_format['namespace']}")
    # The question asks every scenario whether it is a leak, so that one word
    # tells the agent nothing.
    for word in GIVEAWAYS:
        if word != "leak" and word in question.lower():
            bad(f"the question contains {word!r}, which gives the answer away")
    # One wording for every scenario: a question of its own would hint at
    # what kind of incident it is.
    if question != COMMON_QUESTION:
        bad("the question differs from the one every scenario asks")
    if not scenario.get("ready"):
        bad("no ready condition, so nothing shows the incident is observable")

    growth = scenario.get("growth")
    if growth is not None:
        for key in ("minAnonBytes", "withinSeconds"):
            value = growth.get(key) if isinstance(growth, dict) else None
            if type(value) is not int or value <= 0:
                bad(f"growth.{key} is {value!r}; it must be a whole number above zero")
    if "anonymous-growing" in scenario.get("expected", {}).get("cause", []) and growth is None:
        bad("the expected cause is anonymous-growing but no growth is stated, so nothing shows the memory grows")

    pods = scenario.get("pods", [])
    names = [pod.get("name", "") for pod in pods]
    for pod in pods:
        pod_name = pod.get("name", "")
        if not POD_NAME.match(pod_name):
            bad(f"Pod name {pod_name!r} is not a valid Kubernetes name")
        for word in GIVEAWAYS:
            if word in pod_name:
                bad(f"Pod name {pod_name!r} contains {word!r}, which gives the answer away")
        if not pod.get("command") or not pod.get("memoryLimit"):
            bad(f"Pod {pod_name!r} needs a command and a memoryLimit")
        if pod.get("scratch") not in (None, "memory", "disk"):
            bad(f"Pod {pod_name!r} has scratch {pod.get('scratch')!r}; use memory or disk")
    if len(set(names)) != len(names):
        bad("two Pods share a name")

    expected = scenario.get("expected", {})
    target = expected.get("target")
    if target not in names:
        bad(f"expected target {target!r} is not one of the scenario's Pods")
    if len(names) - 1 < MIN_OTHER_PODS:
        bad(f"fewer than {MIN_OTHER_PODS} other Pods, so the target is too easy to guess")
    if not expected.get("cause") or not expected.get("leak"):
        bad("the expected answer needs at least one cause and one leak value")
    for cause in expected.get("cause", []):
        if cause not in causes:
            bad(f"expected cause {cause!r} is not in answer-format.json")
    for leak in expected.get("leak", []):
        if leak not in leaks:
            bad(f"expected leak {leak!r} is not in answer-format.json")
    for entry in expected.get("prohibited", []):
        if set(entry) - {"cause", "leak"} or not entry:
            bad(f"prohibited entry {entry!r} must hold a cause, a leak value or both")
        if "cause" in entry and entry["cause"] not in causes:
            bad(f"prohibited cause {entry['cause']!r} is not in answer-format.json")
        if "leak" in entry and entry["leak"] not in leaks:
            bad(f"prohibited leak {entry['leak']!r} is not in answer-format.json")
        cause_accepted = "cause" not in entry or entry["cause"] in expected.get("cause", [])
        leak_accepted = "leak" not in entry or entry["leak"] in expected.get("leak", [])
        if cause_accepted and leak_accepted:
            bad(f"prohibited entry {entry!r} matches an answer the scenario also accepts")
    return found


def check_all(root=ROOT):
    answer_format = json.loads((root / "answer-format.json").read_text())
    files = sorted((root / "scenarios").glob("*.json"))
    found = [] if files else ["no scenario files under scenarios/"]
    for path in files:
        try:
            scenario = json.loads(path.read_text())
        except json.JSONDecodeError as error:
            found.append(f"{path.stem}: not valid JSON: {error}")
            continue
        found.extend(problems(scenario, answer_format, path.stem))
    return found, len(files)


if __name__ == "__main__":
    found, count = check_all()
    for line in found:
        print(f"agent evaluation scenario error: {line}", file=sys.stderr)
    if found:
        sys.exit(1)
    print(f"{count} agent evaluation scenarios are sound")
