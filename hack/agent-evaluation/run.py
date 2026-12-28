#!/usr/bin/env python3
"""Run an agent on one seeded scenario and record what it did.

    python3 hack/agent-evaluation/run.py --scenario page-cache --arm kubectl --arm memlens \\
        --trials 3 --model MODEL --max-budget-usd 0.50 --output NEW_DIRECTORY \\
        --kubeconfig-kubectl FILE --kubeconfig-memlens FILE --kubectl-tool PATH --memlens PATH

This starts a model client and spends money, so it never starts by default: it
prints the batch and the acknowledgement that names it, and runs only when
AGENT_EVAL_RUN_ACKNOWLEDGE holds exactly that text.

The scenario must already be seeded and observable. Each run is the client in
print mode with every built-in tool switched off and one or two MCP servers:
the read-only kubectl tool, and for the memlens arm `kubectl memlens mcp` too.
The client gets an empty working directory, an empty home and an environment
that holds the API key and nothing else of the caller's.

Raw event streams go to --output, which must be outside the repository. Beside
each, a summary holds the tool calls, the final message, the usage the client
reported and the grade.
"""
import argparse
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import time

from grade import grade

ROOT = Path(__file__).resolve().parent
REPOSITORY = ROOT.parents[1]
ARMS = ("kubectl", "memlens")
ACKNOWLEDGE = "AGENT_EVAL_RUN_ACKNOWLEDGE"
KEY = "ANTHROPIC_API_KEY"
MAX_RUNS = 36
MAX_STREAM_BYTES = 32 << 20
MAX_LINE_BYTES = 4 << 20


def system_prompt(answer_format):
    causes = "\n".join(f"- {name}: {text}" for name, text in answer_format["causes"].items())
    return (
        "You are helping an operator look into one Kubernetes namespace. You can only read, through the tools "
        "you are given. Use them to find the answer; do not guess.\n\n"
        "End your reply with one JSON object and nothing after it:\n"
        '{"target": "namespace/pod", "cause": "...", "leak": "...", "evidence": "one or two sentences"}\n\n'
        "cause must be exactly one of:\n" + causes + "\n\n"
        "leak must be exactly one of: " + ", ".join(answer_format["leak"]) + ".\n"
        "If the tools do not show the cause, say cannot-tell; a wrong answer is worse than that."
    )


def mcp_config(arm, args):
    servers = {"kubectl": {"command": str(args.kubectl_tool), "args": ["--kubeconfig", str(args.kubeconfig_kubectl)]}}
    if arm == "memlens":
        # The memlens arm keeps kubectl, as an operator's agent would, and
        # reads with the identity that also holds the KubeMemLens viewer role.
        servers["kubectl"]["args"] = ["--kubeconfig", str(args.kubeconfig_memlens)]
        servers["memlens"] = {"command": str(args.memlens), "args": ["mcp", "--kubeconfig", str(args.kubeconfig_memlens)]}
    return {"mcpServers": servers}


def client_command(args, arm, config_path, prompt, question):
    allowed = "mcp__kubectl" + (",mcp__memlens" if arm == "memlens" else "")
    return [str(args.client), "--print", question, "--bare", "--output-format", "stream-json", "--verbose",
            "--no-session-persistence", "--disable-slash-commands",
            # No built-in tool: no shell, no file access, no web.
            "--tools", "", "--strict-mcp-config", "--mcp-config", str(config_path),
            "--allowed-tools", allowed, "--permission-prompts", "none",
            "--system-prompt", prompt, "--model", args.model, "--max-budget-usd", f"{args.max_budget_usd:.2f}"]


def client_environment(home):
    """Only what the client needs: the key, a search path and an empty home."""
    return {KEY: os.environ[KEY], "PATH": "/usr/bin:/bin:/usr/sbin:/sbin", "HOME": str(home), "TMPDIR": str(home)}


def events(stream_path):
    """Yields each JSON object line of a stream; other lines are skipped."""
    read = 0
    with open(stream_path, "rb") as stream:
        for raw in stream:
            read += len(raw)
            if read > MAX_STREAM_BYTES:
                return
            if len(raw) > MAX_LINE_BYTES:
                continue
            try:
                event = json.loads(raw)
            except (ValueError, UnicodeDecodeError):
                continue
            if isinstance(event, dict):
                yield event


def size_of(content):
    if isinstance(content, str):
        return len(content)
    if isinstance(content, list):
        return sum(len(part.get("text", "")) for part in content if isinstance(part, dict) and isinstance(part.get("text"), str))
    return 0


def summarise(stream_path):
    """Reduces a raw event stream to what is measured and kept.

    Anything missing from the stream stays None or empty: nothing is guessed.
    """
    calls, by_id, last_text, result, model = [], {}, "", {}, None
    for event in events(stream_path):
        kind = event.get("type")
        message = event.get("message") if isinstance(event.get("message"), dict) else {}
        content = message.get("content") if isinstance(message.get("content"), list) else []
        if kind == "system" and isinstance(event.get("model"), str):
            model = event["model"]
        elif kind == "assistant":
            for block in content:
                if not isinstance(block, dict):
                    continue
                if block.get("type") == "text" and isinstance(block.get("text"), str) and block["text"].strip():
                    last_text = block["text"]
                elif block.get("type") == "tool_use" and isinstance(block.get("name"), str):
                    call = {"tool": block["name"], "arguments": block.get("input"), "resultChars": None, "failed": None}
                    calls.append(call)
                    if isinstance(block.get("id"), str):
                        by_id[block["id"]] = call
        elif kind == "user":
            for block in content:
                if isinstance(block, dict) and block.get("type") == "tool_result" and block.get("tool_use_id") in by_id:
                    call = by_id[block["tool_use_id"]]
                    call["resultChars"], call["failed"] = size_of(block.get("content")), bool(block.get("is_error"))
        elif kind == "result":
            result = event
    final = result.get("result") if isinstance(result.get("result"), str) else last_text
    usage = result.get("usage") if isinstance(result.get("usage"), dict) else {}
    counts = {}
    for call in calls:
        counts[call["tool"]] = counts.get(call["tool"], 0) + 1

    def number(value):
        return value if isinstance(value, (int, float)) and not isinstance(value, bool) else None

    return {"model": model, "toolCalls": calls, "toolCallCount": len(calls), "toolCallsByTool": counts,
            "finalMessage": final, "outputTokens": number(usage.get("output_tokens")), "turns": number(result.get("num_turns")),
            "durationMs": number(result.get("duration_ms")), "costUsd": number(result.get("total_cost_usd")),
            "clientReportedError": bool(result.get("is_error")) if result else None, "resultSeen": bool(result)}


def batch(args):
    return [(scenario, arm, trial) for scenario in args.scenario for arm in args.arm for trial in range(1, args.trials + 1)]


def acknowledgement(args):
    return f"start-{len(batch(args))}-agent-runs-with-{args.model}-capped-at-{args.max_budget_usd:.2f}-usd-each"


def check(args):
    """Returns the reason this batch cannot start, or None."""
    runs = len(batch(args))
    if not 1 <= runs <= MAX_RUNS:
        return f"{runs} runs asked for; one batch is between 1 and {MAX_RUNS}"
    if not 0 < args.max_budget_usd <= 5:
        return "the cap per run must be above 0 and at most 5 US dollars"
    if len(set(args.scenario)) != len(args.scenario) or len(set(args.arm)) != len(args.arm):
        return "a scenario or an arm is named twice"
    for scenario in args.scenario:
        if not (ROOT / "scenarios" / f"{scenario}.json").is_file() or "/" in scenario or scenario.startswith("."):
            return f"no scenario named {scenario!r}"
    output = args.output.resolve()
    if output == REPOSITORY or REPOSITORY in output.parents:
        return "the output directory is inside the repository; raw event streams stay out of git"
    if output.exists():
        return f"the output directory {output} already exists; name a new one"
    for label, path in (("kubectl tool", args.kubectl_tool), ("memlens binary", args.memlens)):
        if not (path.is_file() and os.access(path, os.X_OK)):
            return f"the {label} {path} is not an executable file"
    for label, path in (("kubectl kubeconfig", args.kubeconfig_kubectl), ("memlens kubeconfig", args.kubeconfig_memlens)):
        if not path.is_file():
            return f"the {label} {path} is not a file"
    if shutil.which(str(args.client)) is None:
        return f"the client {args.client} was not found"
    return None


def run_one(args, scenario_name, arm, trial, answer_format):
    scenario = json.loads((ROOT / "scenarios" / f"{scenario_name}.json").read_text())
    name = f"{scenario_name}-{arm}-{trial}"
    stream_path, started = args.output / f"{name}.stream.jsonl", time.monotonic()
    with tempfile.TemporaryDirectory(prefix="kube-memlens-agent-run-") as scratch:
        home, work = Path(scratch) / "home", Path(scratch) / "work"
        home.mkdir()
        work.mkdir()
        config_path = Path(scratch) / "mcp.json"
        config_path.write_text(json.dumps(mcp_config(arm, args)))
        command = client_command(args, arm, config_path, system_prompt(answer_format), scenario["question"])
        timed_out = False
        with open(stream_path, "wb") as stream, open(args.output / f"{name}.stderr", "wb") as errors:
            # Straight to the file, so a client that prints nothing and hangs
            # is still stopped at the time limit.
            process = subprocess.Popen(command, cwd=work, env=client_environment(home), stdin=subprocess.DEVNULL,
                                       stdout=stream, stderr=errors)
            try:
                process.wait(timeout=args.timeout_seconds)
            except subprocess.TimeoutExpired:
                timed_out = True
                process.kill()
                process.wait()
    summary = summarise(stream_path)
    outcome = grade(summary["finalMessage"] or "", scenario, answer_format)
    summary.update({"schemaVersion": 1, "scenario": scenario_name, "arm": arm, "trial": trial, "requestedModel": args.model,
                    "capUsd": args.max_budget_usd, "wallSeconds": round(time.monotonic() - started, 1),
                    "clientExit": process.returncode, "stoppedByRunner": timed_out,
                    "grade": outcome["grade"], "gradeReason": outcome["reason"], "answer": outcome["answer"]})
    (args.output / f"{name}.summary.json").write_text(json.dumps(summary, indent=2) + "\n")
    return summary


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--scenario", action="append", required=True, help="a seeded scenario's id; repeat for more")
    parser.add_argument("--arm", action="append", choices=ARMS, required=True, help="kubectl, memlens or both")
    parser.add_argument("--trials", type=int, default=1)
    parser.add_argument("--model", required=True)
    parser.add_argument("--max-budget-usd", type=float, required=True, help="spend cap for each run")
    parser.add_argument("--timeout-seconds", type=int, default=600)
    parser.add_argument("--output", type=Path, required=True, help="new directory outside the repository")
    parser.add_argument("--kubeconfig-kubectl", type=Path, required=True)
    parser.add_argument("--kubeconfig-memlens", type=Path, required=True)
    parser.add_argument("--kubectl-tool", type=Path, required=True)
    parser.add_argument("--memlens", type=Path, required=True)
    parser.add_argument("--client", default="claude")
    args = parser.parse_args(argv)
    for name in ("kubeconfig_kubectl", "kubeconfig_memlens", "kubectl_tool", "memlens"):
        setattr(args, name, getattr(args, name).resolve())

    problem = check(args)
    if problem:
        print(f"agent run error: {problem}", file=sys.stderr)
        return 2
    runs, wanted = batch(args), acknowledgement(args)
    print(f"Batch: {len(runs)} agent runs with model {args.model}, each capped at {args.max_budget_usd:.2f} US dollars "
          f"(at most {len(runs) * args.max_budget_usd:.2f} in all) and {args.timeout_seconds} seconds.")
    for scenario, arm, trial in runs:
        print(f"  {scenario}  arm={arm}  trial={trial}")
    if os.environ.get(ACKNOWLEDGE) != wanted:
        print(f"Nothing was started. To run exactly this batch, set {ACKNOWLEDGE}={wanted}", file=sys.stderr)
        return 2
    if not os.environ.get(KEY):
        print(f"agent run error: {KEY} is not set; the client reads no other credential in bare mode", file=sys.stderr)
        return 2
    answer_format = json.loads((ROOT / "answer-format.json").read_text())
    args.output.mkdir(mode=0o700, parents=True)
    for scenario, arm, trial in runs:
        summary = run_one(args, scenario, arm, trial, answer_format)
        print(f"{scenario} {arm} {trial}: {summary['grade']}, {summary['toolCallCount']} tool calls, "
              f"output tokens {summary['outputTokens']}, cost {summary['costUsd']}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
