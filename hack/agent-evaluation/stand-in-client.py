#!/usr/bin/env python3
"""Plays the model client in checks, so no check starts an agent or calls a model.

It takes the command line run.py gives the client, starts the MCP servers that
command line names, and makes one real read through each: `kubectl get pods`
through the kubectl tool and, when it is there, memlens_triage. It then prints
an event stream of the shape run.py reads. It diagnoses nothing: its answer is
always cannot-tell, and its evidence line says what the reads returned.

That makes it a check of everything around the agent: that the scenario is
seeded when a run starts, that each arm's servers start in the client's bare
environment, and that they can read with the identity they were given.
"""
import json
import re
import select
import subprocess
import sys


def call(server, tool, arguments):
    """One tools/call against a stdio MCP server; returns (text, failed)."""
    process = subprocess.Popen([server["command"], *server.get("args", [])], stdin=subprocess.PIPE,
                               stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
    try:
        for message in (
            {"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": {
                "protocolVersion": "2025-06-18", "capabilities": {}, "clientInfo": {"name": "stand-in-client", "version": "0"}}},
            {"jsonrpc": "2.0", "method": "notifications/initialized"},
            {"jsonrpc": "2.0", "id": 2, "method": "tools/call", "params": {"name": tool, "arguments": arguments}},
        ):
            process.stdin.write(json.dumps(message) + "\n")
        process.stdin.flush()
        while select.select([process.stdout], [], [], 60)[0]:
            line = process.stdout.readline()
            if not line:
                break
            try:
                reply = json.loads(line)
            except ValueError:
                continue
            if reply.get("id") == 2:
                result = reply.get("result") or {}
                text = "".join(part.get("text", "") for part in result.get("content", []) if isinstance(part, dict))
                if "error" in reply:
                    return json.dumps(reply["error"]), True
                return text, bool(result.get("isError"))
        return "no reply from the server: " + process.stderr.read(2000) if process.poll() is not None else "no reply in 60 seconds", True
    finally:
        process.kill()
        process.wait()


def main():
    argv = sys.argv[1:]
    question = argv[argv.index("--print") + 1]
    servers = json.load(open(argv[argv.index("--mcp-config") + 1]))["mcpServers"]
    namespace = re.search(r"namespace (\S+?)[ .]", question).group(1)
    events, evidence, first = [{"type": "system", "subtype": "init", "model": "stand-in-client"}], [], ""

    def record(number, server, tool, arguments):
        text, failed = call(servers[server], tool, arguments)
        events.append({"type": "assistant", "message": {"content": [
            {"type": "tool_use", "id": f"t{number}", "name": f"mcp__{server}__{tool}", "input": arguments}]}})
        events.append({"type": "user", "message": {"content": [
            {"type": "tool_result", "tool_use_id": f"t{number}", "is_error": failed, "content": [{"type": "text", "text": text}]}]}})
        return text, failed

    text, failed = record(1, "kubectl", "kubectl", {"args": ["get", "pods", "-n", namespace, "-o", "name"]})
    pods = sorted(text.split()) if not failed else []
    first = pods[0].split("/", 1)[1] if pods else "none"
    evidence.append("kubectl failed: " + text[:200] if failed else "kubectl listed " + ",".join(pods))
    if "memlens" in servers:
        text, failed = record(2, "memlens", "memlens_triage", {"namespace": namespace})
        try:
            seen = json.loads(text)["data"]["summary"]["podsSeen"]
            evidence.append(f"memlens_triage podsSeen={seen}")
        except (ValueError, KeyError, TypeError):
            evidence.append("memlens_triage gave no summary: " + text[:200])
    answer = {"target": f"{namespace}/{first}", "cause": "cannot-tell", "leak": "cannot-tell", "evidence": "; ".join(evidence)}
    final = "A stand-in client diagnoses nothing.\n" + json.dumps(answer)
    events.append({"type": "assistant", "message": {"content": [{"type": "text", "text": final}]}})
    events.append({"type": "result", "subtype": "success", "is_error": False, "result": final, "num_turns": len(events) // 2,
                   "duration_ms": 0, "total_cost_usd": 0, "usage": {"output_tokens": 0}})
    for event in events:
        print(json.dumps(event))


if __name__ == "__main__":
    main()
