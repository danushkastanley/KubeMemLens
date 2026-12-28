# Cost estimates

`kubectl memlens recommend` can price what it observed, using prices you
supply in a local file. It prices three amounts of memory for a Pod or a
workload, and the CPU request if you give a CPU price.

It does not suggest a request or a limit. The amounts are prices of what was
observed, and they do not say what the request should be. The design and its
reasons are in
[ADR 0043](adr/0043-price-requested-and-used-memory-from-an-operator-price-file.md).

## The price file

```yaml
apiVersion: memlens.kubememlens.io/v1
kind: Prices
currency: USD
memory:
  perGiBMonth: "3.20"
cpu:
  perCoreMonth: "24.00"
```

- `currency` is a label of three upper-case letters. Nothing is converted.
- `memory.perGiBMonth` is required. `cpu` is optional.
- Prices are quoted decimal strings: digits, with at most 12 before the point
  and 6 after. A number without quotes, a sign, an exponent, a separator or a
  currency symbol is refused.
- One price applies to the whole cluster.
- A month is 730 hours.
- Unknown fields, duplicate keys, a file over 64 KiB and anything that is not
  a regular file are refused. A file that cannot be used ends the command with
  exit status 2 before anything is read from the cluster.

Prices are read from this file only. KubeMemLens never fetches a price, and
the file's contents are not sent to the collector or the agent.

## Running it

```sh
kubectl memlens recommend pod checkout-7c9f -n shop --prices prices.yaml
kubectl memlens recommend workload deployment/checkout -n shop --prices prices.yaml -o json
```

Without `--prices` there is no cost section. No default path is read.

```text
Cost per month (730 hours), for this Pod, from your price file:
  Memory price: 3.20 USD per GiB
  Requested: 2.00 GiB, 6.40 USD
  Peak used since 2026-12-24T09:14:00Z: 768.00 MiB, 2.40 USD
  Requested and not used since 2026-12-24T09:14:00Z: 1.25 GiB, 4.00 USD
  CPU requested: 500m at 24.00 USD per core, 12.00 USD
  These are prices of what was observed. They do not say what the request should be.
```

## What each amount is

| Amount | Meaning |
| --- | --- |
| Requested | The memory request Kubernetes has, summed over the running containers that have one |
| Peak used | The sum of each container's `memory.peak`: the most it has been charged since it started. `peakSince` is when the youngest of those containers started |
| Requested and not used | For each container, the request less the peak where the request is larger, then summed |
| CPU requested | The CPU request, summed over the running containers that have one |

The last memory amount is worked out for each container first. A container
whose peak is above its request has nothing spare, and it does not cancel
another container's spare request.

Peak and "requested and not used" cover only containers with both a request
and a peak reading. `containersWithPeak` in structured output says how many.

Amounts are rounded half up to two decimal places. CPU use is not priced: the
evidence holds CPU time over one scan interval, which is not a basis for a
monthly figure.

## Structured output

`-o json` and `-o yaml` add an optional `cost` object to the recommendation.
The recommendation's schema version does not change, and the published schema
is `schemas/Recommendation.v1.schema.json`.

```json
"cost": {
  "currency": "USD",
  "hoursPerMonth": 730,
  "memory": {
    "pricePerGiBMonth": "3.20",
    "requested": {"bytes": 2147483648, "perMonth": "6.40"},
    "peak": {"bytes": 805306368, "perMonth": "2.40"},
    "requestedAbovePeak": {"bytes": 1342177280, "perMonth": "4.00"},
    "peakSince": "2026-12-24T09:14:00Z",
    "containersWithPeak": 1
  },
  "cpu": {"pricePerCoreMonth": "24.00", "requestedMillis": 500, "requestedPerMonth": "12.00"},
  "caveats": [{"code": "request-not-set", "text": "..."}]
}
```

Money is a string, so no rounding is added by a JSON reader.

## Caveats

| Code | Meaning |
| --- | --- |
| `peak-window-unknown` | When the containers started could not be read, so the period the peak covers is not known |
| `peak-window-short` | The youngest container started under 24 hours ago |
| `request-not-set` | A container has no memory request; nothing is priced for it |
| `peak-unavailable` | A container has no peak reading; it is left out of the peak and of the request above peak |
| `replicas-differ` | A workload's amounts are summed over the Pods observed now, not averaged over the month |

## Limits

- **The peak's period needs one extra read.** The evidence does not hold when
  a container started, so `recommend --prices` reads each Pod's own status
  from the Kubernetes API with your access (`get` on `pods` in that
  namespace). If that is refused, the Pod has been replaced since the evidence
  was taken, or a container with a peak has no start time, the block carries
  `peak-window-unknown` and no `peakSince`. The amounts are the same either
  way.
- A workload with more than 20 Pods reports the period as not known, so the
  command does not read every replica.
- The extra read is made only over the Kubernetes API connection. With a
  direct collector URL or the service proxy the period is not known.
- A workload's figure covers the replicas seen now. It is not a monthly average.
- A container that is not running is not priced.
- There is no cost section for a Pod that has been removed, with `--volumes`,
  or in restricted mode, where there is no request or peak to price.
  `--prices` in restricted mode is refused.
- `memlens_recommend`, the MCP tool, returns the cost section only when the
  server was started with `kubectl memlens mcp --prices <file>`. An agent
  cannot pass a price.
- Node cost, idle Node capacity and cluster totals are not covered.
