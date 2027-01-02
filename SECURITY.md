# Security Policy

## Report a vulnerability

Do not open a public issue for a suspected vulnerability.

Use the repository's [private security advisory form](https://github.com/danushkastanley/KubeMemLens/security/advisories/new). If you cannot use GitHub, email [security@kubememlens.com](mailto:security@kubememlens.com).

Include only the information needed to reproduce and assess the issue:

- affected commit or version;
- deployment mode and Kubernetes/runtime versions;
- impact and required attacker access;
- reproduction steps or a minimal proof of concept;
- suggested remediation, if known.

Do not include real cluster credentials, tokens, Pod data, logs containing identifiers, or other sensitive production information. Use synthetic names and redacted evidence.

## Supported versions

Published standard `1.x` releases receive security fixes in the newest release; upgrade to it to receive them. Historical prereleases receive fixes on a best-effort basis. The separately packaged eBPF development extension retains its own support status.

The [support and compatibility contract](docs/compatibility.md) is the canonical source for environment, tenant, availability and data-exposure claims. The candidate's shared-cluster claim remains limited to its recorded security and provider evidence.

| Version | Supported |
|---|---|
| Newest published stable `1.x` | Security fixes |
| Earlier published stable `1.x` | Fixed by upgrading to the newest `1.x` |
| `1.x.y-rc.N` | Best effort, pre-release |
| `0.0.1-alpha.x` | Best effort, pre-release |
| Unreleased `main` | Best effort |

## Response expectations

Reports are handled on a best-effort basis. The maintainer will aim to acknowledge a complete report within seven days, coordinate remediation and disclosure with the reporter, and credit the reporter if requested. This is a target, not a contractual service-level agreement.

The primary security maintainer owns initial triage. The backup security maintainer
named in [MAINTAINERS.md](MAINTAINERS.md) owns acknowledgement and handover when
the primary is unavailable. A release cannot be promoted to v1 while either role
is vacant.

## Remediation targets

These are operating targets, not guaranteed response times. The clock starts
after a report is confirmed and scoped.

| Severity | Target action |
|---|---|
| Critical or actively exploited | Contain immediately where practical; aim to publish a fix or explicit mitigation within 7 days |
| High | Aim to publish a fix within 14 days |
| Medium | Aim to publish a fix within 30 days; at 60 days require an explicit mitigation, affected-support withdrawal, or documented release block until fixed |
| Low | Address in the next suitable planned release or document why it is accepted |

If maintainer capacity cannot support a safe fix in the target window, the
project will narrow or withdraw the affected support claim and publish an
advisory or mitigation when disclosure is safe. Security fixes use a new
version; published tags, images, charts, archives, and release assets are never
overwritten.

Dependency, secret, vulnerability-reporting, embargo, release and account-
recovery procedures are in the [maintainer security operations runbook](docs/security/maintainer-operations.md).

## Scope

Security-sensitive areas include:

- host cgroup access and the node agent security context;
- Kubernetes RBAC and NetworkPolicy;
- collector ingestion, service-proxy access, and metrics exposure;
- snapshot parsing, resource limits, and denial-of-service resistance;
- container images, Helm packaging, release provenance, and dependencies.

Installation and usage questions belong in [SUPPORT.md](SUPPORT.md). Private
vulnerability reporting is not a private support channel.

## Security update history

### v1.1.0

The source uses Go 1.27.5 across all three modules and pinned builders, and
`golang.org/x/net` 0.64.0, to address six advisories that govulncheck reports
as reachable: [GO-2026-7037](https://pkg.go.dev/vuln/GO-2026-7037),
[GO-2026-7038](https://pkg.go.dev/vuln/GO-2026-7038),
[GO-2026-7039](https://pkg.go.dev/vuln/GO-2026-7039),
[GO-2026-7049](https://pkg.go.dev/vuln/GO-2026-7049),
[GO-2026-7051](https://pkg.go.dev/vuln/GO-2026-7051) and
[GO-2026-7052](https://pkg.go.dev/vuln/GO-2026-7052). They are excessive memory
or CPU use in `encoding/json`, `mime/multipart`, `net/http` and IDNA
processing, and an HTTP/2 connection pooling fault behind an HTTPS proxy. No
exploit has been reproduced in KubeMemLens. Trace bundle validation requires
the same compiler version. This change does not replace published binaries or
previously signed engine bundles; deployment requires the separately verified v1.1.0
release.

The OpenTelemetry trace exporters, indirect dependencies of the collector
through `k8s.io/apiserver`, are updated to 1.48.0 in the standard and trace
modules for [GHSA-49pp-h3pg-v763](https://github.com/advisories/GHSA-49pp-h3pg-v763),
[GHSA-fjhj-hvgg-j937](https://github.com/advisories/GHSA-fjhj-hvgg-j937) and
[GHSA-g3pw-h497-xqr9](https://github.com/advisories/GHSA-g3pw-h497-xqr9).
govulncheck reports none of them as reachable.

Explanations no longer carry tenant-chosen text in sentences. Container names,
owner references, runtime classes and termination reasons are chosen by whoever
deploys a workload, and six sentences of a Pod explanation repeated them, so an
AI agent could read such text as KubeMemLens speaking. The sentences use fixed
wording. In JSON and YAML documents and in MCP results, a name, kind or reason
that is not a plain Kubernetes name is written as the empty string with a
caveat. Text output for people still shows the value, with terminal control
characters replaced, so this does not protect an agent that reads text output.
The
[agent output threat model](docs/security/agent-output-threat-model.md) records
the rules.

A caller with no right to read the Pod or the workload itself is refused with
`403` before the collector takes its single volume read slot. Such a caller was
sometimes answered `429`, which hid the refusal and told them that another
caller was reading. The checks on what is read after that, such as listing a
workload's Pods or reading a claim, still run once the slot is held: a caller
who fails only one of those gets `403` when the slot is free and can still get
`429` while another read is in progress.

Installed v1.0.6 binaries and its immutable artefacts are unchanged. The
[changelog](CHANGELOG.md) lists each change, and the
[v1.1.0 preparation record](docs/release-preparation-1.1.0.md) tracks the fresh
scans and remaining publication gates.

### v1.0.6

A redacted incident capture of schema 1 or 2, the default for
`kubectl memlens capture`, kept the real namespace, Pod, node, container, owner
and workload names while declaring `redacted: true`. The source replaces each
name with a capture-local alias, as the newer incident schemas already did.
Captures written by v1.0.5 and earlier still hold real names: check one before
sharing it. `--include-sensitive` captures are unchanged. The
[changelog](CHANGELOG.md) lists each change.

No dependency of the released artefacts changes from v1.0.5. Installed v1.0.5
binaries and its immutable artefacts are unchanged; deploy the new version
only after its signed release is published. The
[v1.0.6 preparation record](docs/release-preparation-1.0.6.md) tracks the fresh
scans and remaining publication gates.

### v1.0.5

The source uses Go 1.27.4 across all three modules and pinned builders to
address [GO-2026-6859](https://pkg.go.dev/vuln/GO-2026-6859)
(CVE-2026-97054), a race in `net/http` that can crash an HTTP/1 server which
uses `MaxBytesReader` when a handler reads the request body while writing
response headers. govulncheck reports the affected package as reachable; no
crash has been reproduced in KubeMemLens. Trace bundle validation requires the
same compiler version.

The same source bounds an agent snapshot's container count before decoding,
keeps a node reporting when one Pod's metadata exceeds the collector's limits,
refuses control characters in agent-supplied text and in replayed incident
bundles, replaces them in every response the CLI and TUI decode, offers a
copyable command only for plain Kubernetes names, limits each producer to one
snapshot in progress with a bounded body read, builds release archives from
modules verified in the build job, makes authenticated ingestion the collector
binary's default, and requires an explicit choice for the plaintext client
path. The
[changelog](CHANGELOG.md) lists each change.

Installed v1.0.4 binaries, its immutable artefacts and previously signed
engine bundles are unchanged; deploy the new version only after its signed
release is published. The
[v1.0.5 preparation record](docs/release-preparation-1.0.5.md) tracks the fresh
scans and remaining publication gates.

### v1.0.3

The source updates `golang.org/x/net` to 0.62.0 in the standard and trace
modules for [CVE-2026-78661](https://www.cve.org/CVERecord?id=CVE-2026-78661),
a denial of service in `x/net/html`. govulncheck reports the affected code as
unreachable from KubeMemLens; the update clears the runtime-image scan.
The indirect `github.com/klauspost/compress` dependency moves to 1.20.3 for
[GO-2026-6865](https://osv.dev/GO-2026-6865), which govulncheck does not report
as called. The signed v1.0.3 release was published on 9 November 2026;
upgrade from v1.0.2 to receive these updates. Published v1.0.2 artefacts are
unchanged. The [v1.0.3 preparation record](docs/release-preparation-1.0.3.md)
records the fresh scans and candidate gates.

### v1.0.2

The source uses Go 1.27.3 across all three modules and pinned builders to
address [GO-2026-6809](https://pkg.go.dev/vuln/GO-2026-6809) in certificate
verification. Trace bundle validation requires the same compiler version.
This change does not replace published binaries or previously signed engine
bundles; deployment requires a separately verified release. The
[v1.0.2 preparation record](docs/release-preparation-1.0.2.md) tracks the fresh
scans, retained advisory and remaining publication gates.

### v1.0.1

The v1.0.1 source updates Go builders to 1.27.2 and `golang.org/x/net` to
0.60.0 across all three modules for the reviewed HTTP and HTTP/2 advisories.
The optional trace worker also uses `github.com/moby/sys/user` 0.4.1.
CEL 0.30.0 and etcd 3.7.1 close the previously recorded package advisories.
The worker SDK uses containerd v2.3.7 instead of v1, with a new engine patch
identity; previously accepted optional engine bundles do not authorise it.
Existing installed binaries and immutable v1.0.0 artefacts are unchanged;
deploy the new version only after its signed release is published.

See the [release preparation record](docs/release-preparation-1.0.1.md) for
verification and publication status. A passing reachability scan does not
claim an advisory-free dependency graph.

### v1.0.0-rc.2

The published `v1.0.0-rc.2` candidate includes gRPC 1.83.2 for the
HTTP/2 fragmented-frame memory-exhaustion and missing-authority denial-of-service advisories. This source change does
not patch the immutable RC1 archives. See [RC2 preparation](docs/release-preparation-rc2.md).

The preparation also updates etcd API/client modules to 3.6.14 and x/crypto to
0.56.0. The preparation record distinguishes patched advisories from remaining
unreachable CEL and unused OpenPGP findings; it does not claim an advisory-free
dependency graph.
