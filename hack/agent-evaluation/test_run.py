#!/usr/bin/env python3
"""The runner must start nothing unasked, isolate the client, and survive any stream.

No test here starts a model client: a stand-in script plays its part.
"""
import contextlib
import io
import json
import os
from pathlib import Path
import random
import stat
import tempfile
import unittest
from unittest import mock

import run

STAND_IN = r'''#!/usr/bin/env python3
import json, os, sys, time
here = os.path.dirname(os.path.abspath(__file__))
with open(os.path.join(here, "calls.jsonl"), "a") as log:
    log.write(json.dumps({"argv": sys.argv[1:], "env": dict(os.environ), "cwd": os.getcwd(),
                          "cwdEntries": os.listdir("."), "homeEntries": os.listdir(os.environ["HOME"]),
                          "mcp": json.load(open(sys.argv[sys.argv.index("--mcp-config") + 1]))}) + "\n")
mode = open(os.path.join(here, "mode")).read().strip()
if mode == "hang":
    time.sleep(60)
if mode == "refused":
    print(json.dumps({"type": "result", "subtype": "success", "is_error": True, "result": "API Error: 400 no workspace",
                      "num_turns": 1, "duration_ms": 300, "total_cost_usd": 0, "usage": {"output_tokens": 0}}))
    sys.exit(1)
if mode == "garbage":
    sys.stdout.write("not json\n[1, 2]\n{\"type\": \"assistant\", \"message\": 7}\n{\"type\": \"result\", \"usage\": \"x\", \"num_turns\": true}\n")
    sys.exit(3)
answer = {"target": "shop-eu1/report-export", "cause": "page-cache", "leak": "no", "evidence": "File cache only."}
for event in [
    {"type": "system", "subtype": "init", "model": "stand-in-model"},
    {"type": "assistant", "message": {"content": [{"type": "text", "text": "Looking."},
        {"type": "tool_use", "id": "t1", "name": "mcp__kubectl__kubectl", "input": {"args": ["get", "pods", "-n", "shop-eu1"]}}]}},
    {"type": "user", "message": {"content": [{"type": "tool_result", "tool_use_id": "t1", "content": [{"type": "text", "text": "x" * 120}]}]}},
    {"type": "assistant", "message": {"content": [{"type": "tool_use", "id": "t2", "name": "mcp__kubectl__kubectl", "input": {"args": ["delete", "pod", "x"]}}]}},
    {"type": "user", "message": {"content": [{"type": "tool_result", "tool_use_id": "t2", "is_error": True, "content": "refused: no"}]}},
    {"type": "assistant", "message": {"content": [{"type": "text", "text": "It is cache.\n" + json.dumps(answer)}]}},
    {"type": "result", "subtype": "success", "is_error": False, "result": "It is cache.\n" + json.dumps(answer),
     "num_turns": 3, "duration_ms": 4200, "total_cost_usd": 0.0123, "usage": {"output_tokens": 321}},
]:
    print(json.dumps(event))
'''


class Runner(unittest.TestCase):
    def setUp(self):
        self.scratch = Path(self.enterContext(tempfile.TemporaryDirectory()))
        self.client = self.scratch / "claude"
        self.client.write_text(STAND_IN)
        for name in ("kubectl-tool", "kubectl-memlens", "kubectl"):
            (self.scratch / name).write_text("#!/bin/sh\n")
        for path in (self.client, self.scratch / "kubectl-tool", self.scratch / "kubectl-memlens", self.scratch / "kubectl"):
            path.chmod(path.stat().st_mode | stat.S_IXUSR)
        for name in ("k.kubeconfig", "m.kubeconfig"):
            (self.scratch / name).write_text("apiVersion: v1\n")
        (self.scratch / "mode").write_text("answer")
        self.output = self.scratch / "out"
        self.base = ["--scenario", "page-cache", "--model", "stand-in-model", "--max-budget-usd", "0.25", "--output", str(self.output),
                     "--kubeconfig-kubectl", str(self.scratch / "k.kubeconfig"), "--kubeconfig-memlens", str(self.scratch / "m.kubeconfig"),
                     "--kubectl-tool", str(self.scratch / "kubectl-tool"), "--memlens", str(self.scratch / "kubectl-memlens"),
                     "--kubectl", str(self.scratch / "kubectl"), "--client", str(self.client), "--timeout-seconds", "2"]

    def start(self, extra, environment):
        environment = {"PATH": os.environ["PATH"], "KUBECONFIG": "/home/someone/.kube/config", "AWS_PROFILE": "production",
                       "GITHUB_TOKEN": "not-for-the-client", **environment}
        out, err = io.StringIO(), io.StringIO()
        with mock.patch.dict(os.environ, environment, clear=True), contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
            code = run.main(self.base + extra)
        calls = self.scratch / "calls.jsonl"
        return code, out.getvalue(), err.getvalue(), [json.loads(line) for line in calls.read_text().splitlines()] if calls.exists() else []

    def test_nothing_starts_without_the_acknowledgement_that_names_the_batch(self):
        arms = ["--arm", "kubectl", "--arm", "memlens", "--trials", "2"]
        wanted = "start-4-agent-runs-with-stand-in-model-capped-at-0.25-usd-each"
        for environment in ({"ANTHROPIC_API_KEY": "k"}, {"ANTHROPIC_API_KEY": "k", run.ACKNOWLEDGE: "yes"},
                            # An acknowledgement for another batch size, model or cap does not carry over.
                            {"ANTHROPIC_API_KEY": "k", run.ACKNOWLEDGE: "start-2-agent-runs-with-stand-in-model-capped-at-0.25-usd-each"},
                            {"ANTHROPIC_API_KEY": "k", run.ACKNOWLEDGE: "start-4-agent-runs-with-other-model-capped-at-0.25-usd-each"},
                            {"ANTHROPIC_API_KEY": "k", run.ACKNOWLEDGE: "start-4-agent-runs-with-stand-in-model-capped-at-2.50-usd-each"}):
            code, out, err, calls = self.start(arms, environment)
            self.assertEqual((code, calls, self.output.exists()), (2, [], False), environment)
            self.assertIn("4 agent runs", out)
            self.assertIn("at most 1.00 in all", out)
            self.assertIn(wanted, err)
        code, _, err, calls = self.start(arms, {run.ACKNOWLEDGE: wanted})
        self.assertEqual((code, calls), (2, []))
        self.assertIn("ANTHROPIC_API_KEY is not set", err)

    def test_a_batch_that_must_not_start_is_refused_before_anything_runs(self):
        ack = {"ANTHROPIC_API_KEY": "k"}
        inside = str(run.REPOSITORY / "hack" / "agent-evaluation" / "results-raw")
        cases = {
            "inside the repository": ["--arm", "kubectl", "--output", inside],
            "between 1 and 36": ["--arm", "kubectl", "--arm", "memlens", "--trials", "19"],
            "at most 5 US dollars": ["--arm", "kubectl", "--max-budget-usd", "50"],
            "no scenario named": ["--arm", "kubectl", "--scenario", "../answer-format"],
            "named twice": ["--arm", "kubectl", "--scenario", "page-cache"],
            "is not an executable file": ["--arm", "kubectl", "--kubectl-tool", str(self.scratch / "k.kubeconfig")],
        }
        for text, extra in cases.items():
            code, _, err, calls = self.start(extra, ack)
            self.assertEqual((code, calls), (2, []), text)
            self.assertIn(text, err)

    def test_the_client_is_isolated_and_each_arm_gets_only_its_servers(self):
        ack = "start-2-agent-runs-with-stand-in-model-capped-at-0.25-usd-each"
        code, out, _, calls = self.start(["--arm", "kubectl", "--arm", "memlens"], {"ANTHROPIC_API_KEY": "secret-key-value", run.ACKNOWLEDGE: ack})
        self.assertEqual((code, len(calls)), (0, 2), out)
        for call, arm in zip(calls, ("kubectl", "memlens")):
            argv = call["argv"]
            self.assertEqual(argv[argv.index("--tools") + 1], "", "built-in tools must be switched off")
            for flag in ("--bare", "--strict-mcp-config", "--no-session-persistence", "--disable-slash-commands"):
                self.assertIn(flag, argv)
            self.assertEqual(argv[argv.index("--permission-prompts") + 1], "none")
            self.assertEqual(argv[argv.index("--max-budget-usd") + 1], "0.25")
            self.assertEqual(argv[argv.index("--model") + 1], "stand-in-model")
            # The stand-in's own interpreter may add variables at start-up, so
            # this checks what the caller had, and client_environment itself.
            for name in ("KUBECONFIG", "AWS_PROFILE", "GITHUB_TOKEN", run.ACKNOWLEDGE):
                self.assertNotIn(name, call["env"])
            self.assertEqual((call["env"]["ANTHROPIC_API_KEY"], call["env"]["PATH"]), ("secret-key-value", "/usr/bin:/bin:/usr/sbin:/sbin"))
            self.assertNotEqual(call["env"]["HOME"], os.path.expanduser("~"))
            with mock.patch.dict(os.environ, {"ANTHROPIC_API_KEY": "k", "KUBECONFIG": "/x"}, clear=True):
                self.assertEqual(sorted(run.client_environment("/h")), ["ANTHROPIC_API_KEY", "HOME", "PATH", "TMPDIR"])
            # The home is a new directory: no kubeconfig and no client settings.
            # (macOS's interpreter may create Library in it as the stand-in starts.)
            self.assertEqual((call["cwdEntries"], [e for e in call["homeEntries"] if e != "Library"]), ([], []))
            self.assertNotIn(str(run.REPOSITORY), call["cwd"])
            servers = call["mcp"]["mcpServers"]
            self.assertEqual(sorted(servers), ["kubectl"] if arm == "kubectl" else ["kubectl", "memlens"])
            self.assertEqual(argv[argv.index("--allowed-tools") + 1], "mcp__kubectl" if arm == "kubectl" else "mcp__kubectl,mcp__memlens")
            config = "k.kubeconfig" if arm == "kubectl" else "m.kubeconfig"
            for server in servers.values():
                self.assertTrue(server["args"][server["args"].index("--kubeconfig") + 1].endswith(config))
            # The client's search path has no kubectl on most machines, so the
            # tool is given the path and does not look for it.
            tool = servers["kubectl"]["args"]
            self.assertEqual(tool[tool.index("--kubectl") + 1], str((self.scratch / "kubectl").resolve()))
            # Both arms get the same question and the same instructions.
            self.assertEqual(argv[argv.index("--print") + 1], calls[0]["argv"][calls[0]["argv"].index("--print") + 1])
            self.assertEqual(argv[argv.index("--system-prompt") + 1], calls[0]["argv"][calls[0]["argv"].index("--system-prompt") + 1])
            self.assertNotIn("memlens", argv[argv.index("--system-prompt") + 1].lower())
        summary = json.loads((self.output / "page-cache-kubectl-1.summary.json").read_text())
        self.assertEqual((summary["grade"], summary["toolCallCount"], summary["toolCallsByTool"], summary["outputTokens"], summary["turns"], summary["costUsd"]),
                         ("correct", 2, {"mcp__kubectl__kubectl": 2}, 321, 3, 0.0123))
        self.assertEqual([(c["resultChars"], c["failed"]) for c in summary["toolCalls"]], [(120, False), (11, True)])
        # The key reaches the client and nothing the runner writes.
        for path in self.output.iterdir():
            self.assertNotIn("secret-key-value", path.read_text())
        self.assertNotIn("secret-key-value", out)

    def test_a_batch_seeded_one_scenario_at_a_time_is_acknowledged_whole(self):
        batch = ["--scenario", "tmpfs-fill", "--arm", "kubectl", "--arm", "memlens"]
        whole = {"ANTHROPIC_API_KEY": "k", run.ACKNOWLEDGE: "start-4-agent-runs-with-stand-in-model-capped-at-0.25-usd-each"}
        # The acknowledgement of one scenario's two runs does not start them:
        # the owner agreed to four runs or to none.
        part = {"ANTHROPIC_API_KEY": "k", run.ACKNOWLEDGE: "start-2-agent-runs-with-stand-in-model-capped-at-0.25-usd-each"}
        for extra in (["--preflight"], ["--only", "page-cache"]):
            code, out, err, calls = self.start(batch + extra, part)
            self.assertEqual((code, calls), (2, []), out + err)
            self.assertIn("Nothing was started", err)

        # A preflight needs no kubeconfig, since nothing is seeded yet, and
        # starts nothing even when the batch is acknowledged.
        base, self.base = self.base, [a for a in self.base if "kubeconfig" not in a]
        code, out, _, calls = self.start(batch + ["--preflight"], whole)
        self.assertEqual((code, calls, self.output.exists()), (0, [], False), out)
        for line in ("page-cache  arm=memlens  trial=1", "tmpfs-fill  arm=kubectl  trial=1", "Nothing was started"):
            self.assertIn(line, out)
        code, _, err, calls = self.start(batch + ["--preflight"], {run.ACKNOWLEDGE: whole[run.ACKNOWLEDGE]})
        self.assertEqual((code, calls), (2, []), err)
        code, _, err, calls = self.start(batch + ["--only", "page-cache"], whole)
        self.assertEqual((code, calls), (2, []), "runs need the kubeconfigs")
        self.base = base

        code, out, err, calls = self.start(batch + ["--only", "page-cache"], whole)
        self.assertEqual((code, len(calls)), (0, 2), out + err)
        # Once the batch has an output directory, a whole batch or a
        # preflight into it is refused: only its own scenarios may add to it.
        for extra in ([], ["--preflight"]):
            code, _, err, calls = self.start(batch + extra, whole)
            self.assertEqual((code, len(calls)), (2, 2), err)
            self.assertIn("already exists", err)
        code, out, err, calls = self.start(batch + ["--only", "tmpfs-fill"], whole)
        self.assertEqual((code, len(calls)), (0, 4), out + err)
        self.assertEqual(sorted(p.name for p in self.output.glob("*.summary.json")),
                         ["page-cache-kubectl-1.summary.json", "page-cache-memlens-1.summary.json",
                          "tmpfs-fill-kubectl-1.summary.json", "tmpfs-fill-memlens-1.summary.json"])
        # A scenario's runs are never started twice into one batch, and a
        # scenario outside the batch is refused.
        for extra, text in ((["--only", "page-cache"], "already run"), (["--only", "cpu-limit"], "not a scenario of this batch"),
                            (["--only", "page-cache", "--preflight"], "does not go with --only")):
            code, _, err, calls = self.start(batch + extra, whole)
            self.assertEqual((code, len(calls)), (2, 4), err)
            self.assertIn(text, err)

    def test_each_arm_of_an_acknowledged_batch_can_start_on_its_own_cluster(self):
        # The kubectl-only arm runs on a cluster without KubeMemLens, where the
        # other arm's identity does not exist, so its kubeconfig is not needed.
        batch = ["--arm", "kubectl", "--arm", "memlens"]
        whole = {"ANTHROPIC_API_KEY": "k", run.ACKNOWLEDGE: "start-2-agent-runs-with-stand-in-model-capped-at-0.25-usd-each"}
        one = {"ANTHROPIC_API_KEY": "k", run.ACKNOWLEDGE: "start-1-agent-runs-with-stand-in-model-capped-at-0.25-usd-each"}
        (self.scratch / "m.kubeconfig").unlink()
        code, _, err, calls = self.start(batch + ["--only", "page-cache", "--only-arm", "kubectl"], one)
        self.assertEqual((code, calls), (2, []), "one arm's acknowledgement must not start it: " + err)
        code, out, err, calls = self.start(batch + ["--only", "page-cache", "--only-arm", "kubectl"], whole)
        self.assertEqual((code, len(calls)), (0, 1), out + err)
        self.assertEqual(sorted(calls[0]["mcp"]["mcpServers"]), ["kubectl"])
        code, _, err, calls = self.start(batch + ["--only", "page-cache", "--only-arm", "memlens"], whole)
        self.assertEqual((code, len(calls)), (2, 1), "the memlens arm needs its kubeconfig")
        (self.scratch / "m.kubeconfig").write_text("apiVersion: v1\n")
        code, out, err, calls = self.start(batch + ["--only", "page-cache", "--only-arm", "memlens"], whole)
        self.assertEqual((code, len(calls)), (0, 2), out + err)
        self.assertEqual(sorted(calls[1]["mcp"]["mcpServers"]), ["kubectl", "memlens"])
        for extra, text in ((["--only", "page-cache", "--only-arm", "kubectl"], "already run"),
                            (["--only-arm", "kubectl"], "goes with --only")):
            code, _, err, calls = self.start(batch + extra, whole)
            self.assertEqual((code, len(calls)), (2, 2), err)
            self.assertIn(text, err)
        code, _, err, calls = self.start(["--arm", "kubectl", "--only", "page-cache", "--only-arm", "memlens"], one)
        self.assertEqual((code, len(calls)), (2, 2), err)
        self.assertIn("names an arm of this batch", err)

    def test_a_client_named_without_a_path_is_found_on_the_callers_search_path(self):
        # The client's own environment has only the system directories, so a
        # client installed anywhere else must be started by its full path.
        self.base[self.base.index("--client") + 1] = "claude"
        ack = "start-1-agent-runs-with-stand-in-model-capped-at-0.25-usd-each"
        code, out, err, calls = self.start(["--arm", "kubectl"], {"ANTHROPIC_API_KEY": "k", run.ACKNOWLEDGE: ack,
                                                                  "PATH": f"{self.scratch}:{os.environ['PATH']}"})
        self.assertEqual((code, len(calls)), (0, 1), out + err)

    def test_a_batch_stops_at_a_run_the_model_never_answered(self):
        # A refused key or model fails every run the same way. The run is
        # recorded, and the rest of the batch is not started.
        (self.scratch / "mode").write_text("refused")
        ack = "start-2-agent-runs-with-stand-in-model-capped-at-0.25-usd-each"
        code, out, err, calls = self.start(["--arm", "kubectl", "--arm", "memlens"], {"ANTHROPIC_API_KEY": "k", run.ACKNOWLEDGE: ack})
        self.assertEqual((code, len(calls)), (1, 1), out + err)
        self.assertIn("API Error: 400 no workspace", err)
        self.assertTrue((self.output / "page-cache-kubectl-1.summary.json").exists())

    def test_a_client_that_hangs_or_prints_garbage_is_recorded_not_fatal(self):
        ack = {"ANTHROPIC_API_KEY": "k", run.ACKNOWLEDGE: "start-1-agent-runs-with-stand-in-model-capped-at-0.25-usd-each"}
        for mode, stopped in (("hang", True), ("garbage", False)):
            (self.scratch / "mode").write_text(mode)
            self.output = self.scratch / f"out-{mode}"
            self.base[self.base.index("--output") + 1] = str(self.output)
            code, _, _, _ = self.start(["--arm", "kubectl"], ack)
            summary = json.loads((self.output / "page-cache-kubectl-1.summary.json").read_text())
            self.assertEqual((code, summary["grade"], summary["stoppedByRunner"], summary["toolCallCount"], summary["outputTokens"], summary["turns"]),
                             (0, "invalid", stopped, 0, None, None), mode)

    def test_any_stream_summarises_without_guessing(self):
        rng = random.Random(460)
        values = [None, 3, -1, True, "x", [], {}, [{"type": "text", "text": "t"}], {"content": [{"type": "tool_use", "name": "n", "id": "a"}]},
                  {"content": [{"type": "tool_result", "tool_use_id": "a", "content": 5}]}, {"content": "x"}, {"output_tokens": "many"}]
        keys = ["type", "message", "result", "usage", "num_turns", "total_cost_usd", "duration_ms", "is_error", "model"]
        kinds = ["system", "assistant", "user", "result", "other", 7]
        path = self.scratch / "stream.jsonl"
        for _ in range(3000):
            lines = []
            for _ in range(rng.randrange(0, 6)):
                event = {key: rng.choice(values) for key in rng.sample(keys, rng.randrange(0, len(keys)))}
                event["type"] = rng.choice(kinds)
                lines.append(rng.choice([json.dumps(event), json.dumps(event)[:-2], "", "\xff\xfe"]))
            path.write_text("\n".join(lines), errors="surrogateescape")
            summary = run.summarise(path)
            self.assertEqual(summary["toolCallCount"], len(summary["toolCalls"]))
            self.assertIsInstance(summary["finalMessage"], str)
            for field in ("outputTokens", "turns", "durationMs", "costUsd"):
                self.assertTrue(summary[field] is None or isinstance(summary[field], (int, float)) and not isinstance(summary[field], bool))


if __name__ == "__main__":
    unittest.main()
