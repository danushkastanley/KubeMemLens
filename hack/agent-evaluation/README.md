# Agent evaluation scenarios

Scripted memory incidents for measuring whether an agent diagnoses them better
with KubeMemLens than with `kubectl` alone (issue 460). This directory holds the
scenarios and their expected answers. Nothing here starts an agent or calls a
model yet, and nothing here is built into a KubeMemLens binary.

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

Every scenario asks the same question, and Pod names are ordinary service
names. The file name and the `about` text describe the incident; an agent never
sees either.

## The expected answer

`expected.cause` and `expected.leak` list the answers scored as correct.
`expected.prohibited` lists answers that fail the run outright, such as calling
page cache a leak. An entry with both a cause and a leak value is prohibited
only when both match.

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

That run seeds one scenario at a time, removes it, and deletes the cluster. It
is opt-in and no CI lane runs it.

## Read-only

The verifier gives each identity the built-in `view` role in the scenario
namespace, and one of them `kube-memlens-namespace-viewer` as well. It fails if
either can exec, attach or port-forward into a Pod, proxy to a node, read a
Secret, or create, change or delete anything.
