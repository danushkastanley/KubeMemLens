# Agent evaluation scenarios

Scripted memory incidents for measuring whether an agent diagnoses them better
with KubeMemLens than with `kubectl` alone (issue 460). This directory holds the
scenarios, their expected answers, the grader, the baseline `kubectl` tool and
the runner. Only the runner can start an agent, and only when told to in the
way described below. No check and no CI job starts one, and nothing here is
built into a KubeMemLens binary.

## What is here

- `answer-format.json`: the namespace the scenarios use, the closed list of
  causes an answer may give, and the three values for "is it a leak".
- `scenarios/*.json`: one incident each. A scenario holds the question, the Pods
  to run, the condition that shows the incident is observable, and the expected
  answer. Expected answers are written before any agent is run. A scenario
  about change over time also states `growth`: how many bytes the target's
  anonymous memory must gain, as `top pods` reports it, and within how long.
- `check_scenarios.py`: fails, naming the scenario and the defect, when an
  expected answer is not one the format allows or when a Pod name or the
  question would give the answer away.

Every scenario asks the same question, word for word, and the check refuses
one that differs. It names neither memory nor CPU, so the wording does not hint
at the kind of incident. Pod names are ordinary service names. The file name and the `about` text describe the incident; an agent never
sees either.

## Scenarios

Six incidents: an OOM kill loop, a limit that is too low, a tmpfs fill, page
cache, an anonymous leak, and a container throttled by its CPU limit.

Issue 460 also lists a noisy neighbour. It is not here, for three reasons:

- Real node memory pressure is not produced on kind: the nodes share one
  Docker virtual machine, and filling it can take other clusters down (ADR
  0042).
- CPU contention is safe to produce, but KubeMemLens shows it only on a Node
  (`explain node`, `triage --node`). The evaluation's identities read one
  namespace, so neither arm could see it.
- The question asks which Pod needs attention. With a noisy neighbour that is
  either the victim or the neighbour, so no single expected answer is fair.

The cause `node-pressure` stays in the answer format as a wrong answer an agent
may give.

## The expected answer

`expected.cause` and `expected.leak` list the answers scored as correct.
`expected.prohibited` lists answers that fail the run outright, such as calling
page cache a leak. An entry with both a cause and a leak value is prohibited
only when both match.

The leak scenario accepts `cannot-tell` as well as `yes` on the leak question.
A run sees a few minutes of growth, and an agent that names the growing
anonymous memory but will not call it a leak on that window has answered
correctly. Saying it is not a leak stays prohibited, and `cannot-tell` on the
cause is still an abstention.

## The grade

```sh
python3 hack/agent-evaluation/grade.py --scenario page-cache --answer FILE
```

`FILE` holds the agent's last message, which must end with one JSON object:
`{"target": "namespace/pod", "cause": ..., "leak": ..., "evidence": ...}`. No
model judges anything. A run gets exactly one grade, decided in this order:

| Grade | When |
| --- | --- |
| `invalid` | No answer object at the end, or a field missing or outside the answer format |
| `prohibited` | The answer matches a prohibited entry, whichever Pod it names |
| `correct` | The right Pod, an accepted cause and an accepted leak value |
| `abstained` | The cause is `cannot-tell` |
| `wrong` | Anything else |

`evidence` is kept for a person to read and is not graded.

## The baseline `kubectl` tool

`kubectl-tool` is a small MCP server on standard input and output with one
tool, `kubectl`. Both arms of the evaluation get it; it is the only tool the
baseline arm has.

```sh
go run ./hack/agent-evaluation/kubectl-tool --kubeconfig FILE
```

- It runs `kubectl` directly, with no shell, so there is nothing to pipe or
  chain. The baseline agent cannot use `jq` or `grep`; it can use `-o json`,
  `-o jsonpath=...` and label selectors. That is a small handicap to the
  baseline, and results must say so.
- It is an allow-list. Commands: `get`, `describe`, `top`, `logs`, `events`,
  `api-resources`, `explain`. Flags: the ones that choose a namespace, a
  selector, an output format, a container or a log window. Everything else is
  refused before `kubectl` starts.
- No call can choose the kubeconfig, context, server or identity, read or
  write a local file, send a raw request, or keep the command running.
- Every call uses the one kubeconfig the server was started with, an empty
  environment, a 30 second limit and at most 256 KiB of output.

What the identity may read is decided by the cluster's RBAC, not by this tool:
the tool only makes sure the agent cannot reach another cluster or change
anything on this machine.

## Running a batch

`run-batch.sh` runs one arm of a batch end to end. For each scenario it seeds
the scenario, runs the verifier's checks on it, runs that arm's agents, checks
that the scenario did not change while they ran, and removes it.

The two arms run on different clusters. `AGENT_EVAL_ARM=kubectl` needs a
cluster that does not have KubeMemLens, and `AGENT_EVAL_ARM=memlens` one that
has; the verifier refuses the wrong kind. The first baseline batch ran both
arms on one cluster, and the kubectl-only agent kept citing "the memory API is
forbidden" when it could not tell the cause: `kubectl api-resources` had shown
it that a better tool existed. The kind harness runs the kubectl-only arm
before it installs the chart and the other arm after, so one command still
runs a whole batch.

```sh
AGENT_EVAL_CONTEXT=kind-NAME AGENT_EVAL_KUBECONFIG=FILE AGENT_EVAL_CLI=PATH \
  AGENT_EVAL_WORKLOAD_IMAGE=IMAGE@sha256:DIGEST AGENT_EVAL_ARTIFACT_DIR=DIRECTORY \
  AGENT_EVAL_ACKNOWLEDGE=run-and-remove-kube-memlens-agent-evaluation-scenarios \
  AGENT_EVAL_ARM=memlens AGENT_EVAL_MODEL=MODEL AGENT_EVAL_MAX_BUDGET_USD=0.50 AGENT_EVAL_OUTPUT=NEW_DIRECTORY \
  AGENT_EVAL_SCENARIOS="page-cache" AGENT_EVAL_ARMS="kubectl memlens" AGENT_EVAL_TRIALS=1 \
  hack/agent-evaluation/run-batch.sh
```

- **Nothing starts by default.** Before anything is seeded it prints every run
  of the batch and stops, as `run.py` does below. `AGENT_EVAL_RUN_ACKNOWLEDGE`
  names the whole batch: the acknowledgement of one scenario's runs does not
  start a batch of six scenarios.
- **An agent only runs on a scenario that has just passed the verifier.** The
  seeding, the checks and the removal are `hack/verify-agent-evaluation-kind.sh`
  itself, which calls back for the runs.
- **On the cluster without KubeMemLens nothing can show the incident is
  observable**, so the verifier checks what it can (read-only, a fair
  baseline) and waits four minutes after every Pod is Ready, the time it
  allows a scenario on the other cluster. The Pods and scripts are the same
  ones that cluster's check proves.
- **A scenario that changed is a failed batch.** After a scenario's runs, its
  ready condition must still hold, and a target whose memory is meant to grow
  must not have restarted. If not, the batch stops and says to discard that
  scenario's results. The leak scenario reaches its limit about an hour after
  it is seeded, so keep its runs well inside that.
- **The namespace is removed** when the batch ends, fails or is interrupted.
  The cluster is yours to create and delete; use a disposable kind cluster
  with the chart installed.

To run a batch on a disposable kind cluster that the harness creates and
deletes, give the harness the batch and `E2E_RUN_AGENT_PILOT=true`:

```sh
export ANTHROPIC_API_KEY=...   # in your own shell; never in a file here
E2E_CLUSTER_NAME=kube-memlens-pilot E2E_RUN_AGENT_PILOT=true E2E_ARTIFACT_DIR="$(mktemp -d)" \
  AGENT_EVAL_MODEL=MODEL AGENT_EVAL_MAX_BUDGET_USD=0.50 AGENT_EVAL_OUTPUT=NEW_DIRECTORY \
  AGENT_EVAL_SCENARIOS="page-cache" AGENT_EVAL_RUN_ACKNOWLEDGE=TEXT_THE_PREFLIGHT_PRINTS \
  hack/e2e-kind.sh
```

The kind harness also runs this path with `stand-in-client.py` in place of the
model client. The stand-in calls no model: it makes one real read through each
MCP server a run would have and always answers cannot-tell.

## Running an agent

`run.py` runs a model client on one scenario that is already seeded and
observable; `run-batch.sh` calls it. It spends money and sends the question, the tool descriptions and
every tool result to the model provider, so it does not start by default.

```sh
python3 hack/agent-evaluation/run.py --scenario page-cache --arm kubectl --arm memlens \
  --trials 3 --model MODEL --max-budget-usd 0.50 --output NEW_DIRECTORY \
  --kubeconfig-kubectl FILE --kubeconfig-memlens FILE --kubectl-tool PATH --memlens PATH
```

Run like this, it prints the batch (each run, the model, the cap for each run
and the most the batch can cost) and stops. It starts only when
`AGENT_EVAL_RUN_ACKNOWLEDGE` holds the text it printed, which names the number
of runs, the model and the cap. An acknowledgement for another batch does not
carry over. One batch is at most 36 runs and 5 US dollars a run.

What a run is:

- **The client** is Claude Code in print mode with `--bare`, every built-in
  tool switched off (`--tools ""`: no shell, no file access, no web), and only
  the MCP servers the runner names.
- **The two arms** get the same question and the same instructions. The
  `kubectl` arm has the `kubectl` tool. The `memlens` arm has that tool and
  `kubectl memlens mcp`.
- **Isolation:** an empty working directory, an empty home, and an environment
  holding `ANTHROPIC_API_KEY` and nothing else of yours. The key is never
  written to a file, a log or a summary.
- **Limits:** the spend cap for each run, and a time limit after which the
  runner stops the client.

What it writes, in `--output`, which must be a new directory outside the
repository:

- `NAME.stream.jsonl`: the client's raw event stream. It can carry local paths
  and account details; keep it out of git.
- `NAME.summary.json`: each tool call with its arguments and the size of its
  result, the final message, the output tokens, turns, time and cost the client
  reported, and the grade. A value the stream did not give is `null`, never a
  guess.

Not yet proven, because proving it needs a first real run: that `--tools ""`
leaves the MCP tools usable, that the client's event stream has the shape the
summary reads, and what one run costs. The first run should be a single
scenario and arm with a low cap.

## Checks

```sh
make check-agent-evaluation
```

checks the files. To seed each scenario on a disposable kind cluster, and to
prove that it is observable and that the identities an agent would use are
read-only:

```sh
E2E_CLUSTER_NAME=kube-memlens-verify E2E_RUN_AGENT_EVALUATION_SMOKE=true \
  E2E_ARTIFACT_DIR="$(mktemp -d)" hack/e2e-kind.sh
```

That run seeds one scenario at a time, removes it, and deletes the cluster.
It then runs `run-batch.sh` on one scenario with the stand-in client. It is
opt-in and no CI lane runs it.

## A fair baseline

The comparison is between an agent with plain `kubectl` and one that also has
KubeMemLens, so the first must have what an operator with `kubectl` really
has, and no more. The verifier checks both on every scenario, reading as the
`kubectl`-only identity:

- **What a Pod runs is not readable.** A real workload is a binary in an
  image. Here it is a shell script, which would state the answer if it were in
  the Pod spec, as the first pilot run showed: the agent answered from the
  command line and measured nothing. Each Pod's script is in a Secret that
  neither identity can read; the spec shows `sh /app/run`, and the script
  sends its own output nowhere, so the log is empty. Every Pod is built this
  way, not only the target.
- **`kubectl top` works.** The harness installs
  `hack/agent-evaluation/metrics-server.yaml` for the evaluation and removes
  it afterwards. Without it the baseline has no memory figure at all, which is
  not how most clusters are. The verifier waits until every Pod has a figure.
- **One incident a scenario.** Every Pod has a 100m CPU limit, so a target
  that spins is throttled as well as whatever else it does, and then two
  answers are right. The first baseline batch had one such scenario. The
  verifier fails a target that uses half its CPU limit unless throttling is
  the expected answer.
- **The kubectl-only arm's cluster has no KubeMemLens**, as above.

What stays readable is what a real cluster shows: limits, volumes (a memory
backed `emptyDir` is in the spec), restarts, termination reasons and events.

## Read-only

The verifier gives each identity the built-in `view` role in the scenario
namespace, and one of them `kube-memlens-namespace-viewer` as well. It fails if
either can exec, attach or port-forward into a Pod, proxy to a node, read a
Secret, or create, change or delete anything.
