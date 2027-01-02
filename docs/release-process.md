# Release Process

KubeMemLens releases are tag-driven but created as GitHub drafts for maintainer review.

## v1.1.0 preparation

The [v1.1.0 preparation record](release-preparation-1.1.0.md) proposes
`v1.1.0-rc.1` followed by exact-byte promotion to `v1.1.0`. It is the first
minor release after `v1.0.0`: it carries `triage`, the local MCP server,
post-mortems for removed Pods, CPU throttling and Node pressure diagnosis, cost
estimates and the other changes listed in the changelog, under snapshot schemas
9 to 13. Preparation does not declare either tag or release published and does
not authorise workflow dispatch or package publication. Exact-tag approval,
independent environment approval and immutable artefact verification remain
required. The v1.0.3-only adopter exception does not automatically apply to
v1.1.0; record its promotion decision separately.

The [v1.0.6](release-preparation-1.0.6.md), [v1.0.5](release-preparation-1.0.5.md),
[v1.0.4](release-preparation-1.0.4.md), [v1.0.3](release-preparation-1.0.3.md),
[v1.0.2](release-preparation-1.0.2.md) and [v1.0.1](release-preparation-1.0.1.md)
preparation records remain historical.

## v1.0.0 maintainer decision — 6 October 2026

For `v1.0.0`, the maintainer accepted the completed project and essential EKS
testing and authorised the existing release workflows and their built-in
checks. User feedback is collected through GitHub issues after release. This
release-specific decision replaces the three-adopter requirement below.
Protected GitHub environment approval, signed artefact verification,
reproducibility and exact-byte promotion remain unchanged. Use
`v1.0.0-rc.3` to freeze the current source before promoting it to `v1.0.0`.

## Pre-release gate

1. Start from a clean, reviewed commit on `main`.
2. Read `README.md` and the canonical support contract, then confirm the target version, maturity label and support rows across `CHANGELOG.md`, chart metadata, installation, security and release notes.
3. Run `make check`; inspect the reported statement coverage rather than treating a percentage as a substitute for behaviour-focused tests.
4. Run Helm lint, rendering, strict schema validation, and the unsafe-replica rejection check.
5. Confirm every provider/runtime claim links to reviewed, version-bound evidence. Do not provision cloud resources merely because its advisory freshness date has passed. If the candidate changes a provider-sensitive boundary, narrow the affected claim or obtain separate approval for a new qualification run. A live-scale claim still requires the reviewed [scale qualification](scale-qualification.md) summary and evaluation for the exact declared profile.
6. Review `govulncheck`, the pinned Trivy configuration/secret/runtime-image scans, licences, RBAC, NetworkPolicy, host mounts, image user, and sensitive metric labels.
7. Check the [current upstream Kubernetes support window](https://kubernetes.io/releases/), move the kind matrix to all three supported minors, and keep each checksum-pinned kubectl on the same minor as its node image.
8. Confirm the rollback path and known limitations.

For a v1 RC, these checks are the pre-candidate gate. The gate includes every
non-adopter security, correctness, privacy, compatibility and release-integrity
prerequisite. It also includes the current dependency and finding queues, the
release documentation, the prepared candidate path, and fresh approval naming
the exact RC tag. OpenSSF Best Practices Passing and the empty ProjectV2
readback are recorded pre-candidate evidence; repeat their live readback if the
external state changes before the exact candidate decision.

Adopter evidence is not a pre-candidate gate. The three reports must identify
one immutable published candidate, so collecting them before that candidate
exists would either test a moving branch or create a circular release gate.
Candidate publication starts the time-boxed adopter path. A count below three
blocks stable v1 promotion, not creation of the reviewed RC.

A support-contract change is a release decision. A new or widened claim must name the exact profile, link reviewed evidence, update the changelog and pass the release documentation gate before a tag is created. Historical provider evidence is never scheduled, run in CI or made a per-release requirement; stale rows are advisory and malformed or tampered rows still fail validation.

The repository has three release-side protections: the `release` environment requires maintainer review and accepts `v*` tags plus protected `main` solely for candidate-draft publication, the active release-tag ruleset prevents ordinary tag creation, movement or deletion, and repository release immutability protects published assets and their tags. Verify the live configuration before tagging:

```sh
hack/release/check_repository_settings.sh
```

## Build

Push an annotated alpha or beta semantic-version tag such as `v0.5.0-alpha.1`. The legacy prerelease workflow intentionally does not accept RC or stable tags. It has four jobs:

- The read-only build job validates the annotated semantic tag, creates the six CLI archives and their SBOMs, and builds the multi-architecture image once as a timestamp-normalised OCI archive. Signatures and provenance are attached after the immutable digest exists, so they do not change the product image.
- The same job scans the exact amd64 image manifest, strictly lints and schema-validates the chart, packages the chart, creates its SPDX SBOM, and transfers the complete bundle through a one-day GitHub Actions artefact.
- The reviewed publish job revalidates the bundle, refuses every occupied release/image/chart destination, then imports the OCI archive into GHCR with digest preservation. It does not rebuild the image.
- Image and chart packages are signed and receive GitHub provenance. Their exact digests, tag and commit are written to `release-subjects.txt` before that file enters the signed checksum and provenance set.
- A clean consumer verifies checksums, Cosign identities, GitHub attestations, archive and runtime identity, OCI digests and the packaged-chart install/test/upgrade/rollback/uninstall lifecycle in disposable kind.
- Only after consumer verification succeeds does the workflow create one complete GitHub draft without replacement flags or later asset uploads.

GoReleaser cannot publish directly because `.goreleaser.yml` disables its release publisher and the build job also passes `--skip=publish`. The build job has only `contents: read`. The reviewed registry job has `packages`, `id-token` and `attestations` write permissions but only read access to repository contents. Clean-consumer verification runs in a fresh read-only job, so the candidate CLI never inherits a repository-write token. A final reviewed job receives only the content write needed to create the verified draft and does not execute candidate code. No checkout persists a write credential. No workflow run should be described as successful until the Actions logs and resulting artefacts have been inspected.

## v1 candidate and exact promotion

PROD-012 uses [the candidate evidence register](v1-candidate-evidence.md) and [go/no-go record](v1-go-no-go.md) for the pre-freeze decision. After the candidate tag freezes the source commit, signed manifests and workflow runs become the artefact authority. Append post-freeze evidence and dated decisions to [release evidence issue #50](https://github.com/danushkastanley/KubeMemLens/issues/50); do not rewrite or delete earlier evidence comments. Preparation alone does not authorise a tag, workflow dispatch, package publication or release.

At the candidate stage, create only the annotated `vX.Y.Z-rc.N` tag on the
reviewed `main` commit. The stable tag must not exist yet. After every
pre-candidate blocker closes and fresh approval names that exact RC tag,
dispatch `.github/workflows/candidate.yml` from the RC tag and pass the same tag
as `candidate_tag`. The workflow derives the intended stable identity
`vX.Y.Z` from `vX.Y.Z-rc.N`, creates that prospective stable tag only inside
the credential-free build runner so GoReleaser can validate the intended
identity, and:

- builds prospective `vX.Y.Z` CLI archives twice and compares all six SHA-256 values;
- builds the multi-architecture image twice with a pinned BuildKit, commit-time metadata, `SOURCE_DATE_EPOCH`, timestamp rewriting and no digest-changing inline attestations, then requires identical OCI digests;
- packages the prospective `X.Y.Z` chart twice with the deterministic standard-library packager and compares the bytes;
- publishes only to version-scoped candidate repositories under `ghcr.io/danushkastanley/candidates/X.Y.Z-rc.N/`;
- records the source commit, intended stable tag, archive checksums, candidate image/chart repositories and OCI digests in canonical `candidate-manifest.json`;
- signs and attests the candidate subjects, verifies them as a clean consumer, and creates a draft prerelease for review.

The candidate workflow stops at that draft. After the draft asset inventory has
been reviewed, dispatch `.github/workflows/publish-candidate.yml` from protected
`main` with the same `candidate_tag`. The job checks out and validates that
annotated RC tag, derives the signed source commit from the frozen tag rather
than the workflow-dispatch commit, downloads every draft asset by release-asset
ID, verifies the candidate-workflow signatures, canonical manifest, checksums,
exact subject inventory and complete asset set, re-reads the unchanged draft,
then changes only `draft` to `false`. It has no build, upload, replacement or
package-write path. A partial, changed, duplicate or already published release
fails closed.

The candidate bytes deliberately carry the intended stable identity. Their RC status comes from the candidate repository path, signed manifest, prerelease tag and GitHub prerelease, not from changing the product bytes. This is the only supported way to keep correct stable metadata while later preserving every CLI archive byte, image digest and chart digest. If that identity model is rejected, update the PROD-012 contract before creating a candidate; do not relabel RC bytes as stable or call a rebuild an exact promotion.

The README, installation guide and chart README describe only the stable
release. The CLI archives and chart package ship those README files and
promotion keeps their bytes, so a candidate path written there would remain in
the stable release. `hack/release/create_candidate_draft.sh` writes the
candidate chart path, image repository and digests into the prerelease notes
from the signed `candidate-manifest.json`, and `hack/check-release-contract.sh`
rejects any candidate path or RC version in those guides.

Publishing the candidate supplies the evidence that cannot exist at the
pre-candidate stage: frozen artefact identities, two-build reproducibility,
clean-consumer lifecycle results and the immutable version adopters must test.
The real candidate run also closes the deferred execution evidence from
PROD-010. It must not be treated as a missing prerequisite for its own launch.

Post the candidate workflow URL, published prerelease URL, signed manifest,
checksums, image and chart digests, reproducibility result and clean-consumer
result as a new comment on release evidence issue #50. Each adopter report must
link the same candidate identity. The repository documents remain the frozen
pre-candidate snapshot because stable promotion requires the candidate and GA
tags to target the same commit.

After the time-boxed adopter path and every go/no-go field passes, obtain fresh
approval for the exact stable tag and publication. Only then create the
annotated `vX.Y.Z` tag on the same commit as the published candidate. Dispatch
`.github/workflows/promote.yml` from that stable tag with both the candidate and
stable tags. The promotion workflow contains no GoReleaser, Docker build or
Helm-package step. It verifies the published candidate prerelease, signatures,
attestations, same-commit binding and signed manifest; copies the image and chart
by digest; reuses the exact candidate archives and chart package; generates only
stable publication envelopes; and repeats clean-consumer verification before
creating a stable draft.

Promotion is exact-idempotent. An absent destination is copied. A destination already bound to the expected digest is accepted for safe resumption. Any different digest fails closed. Candidate and promotion Actions artefacts are temporary transport only; the published candidate prerelease and its signed manifest are the durable promotion source.

Before approving either protected promotion job, the environment reviewer must
read release evidence issue #50 and confirm three accepted adopter reports, the
dated primary and backup reviews, exact stable-tag approval and unchanged
candidate subjects. Add the stable workflow and draft-release results to the
issue before publishing the stable draft.

No RC or stable workflow is automatic. Run candidate builds and stable promotion against the selected tag ref so the keyless certificate identity is bound to that immutable tag. Run candidate-draft publication from protected `main`; it executes the frozen tag's reviewed helper and verifies the candidate workflow's tag-bound identity before publication. The protected `release` environment and independent reviewer remain required for candidate subject publication, candidate-draft publication, digest promotion and final draft creation.

Trivy runs from the official `0.72.0` image pinned by immutable digest. KubeMemLens does not use mutable Trivy action tags: Aqua Security's [March 2026 advisory](https://github.com/aquasecurity/trivy/security/advisories/GHSA-69fq-xp46-6x23) documented compromised action tags and explicitly identifies digest-pinned images as unaffected. Version and digest upgrades require reviewing the official immutable release and rerunning all three scans locally or in CI.

The Syft installer action is commit-pinned and requests Syft `v1.49.0` explicitly. This release adds support for selecting images from a multi-platform OCI index. The workflow produces separate `linux/amd64` and `linux/arm64` image SBOMs, while the release archives retain platform-specific SBOMs for every published CLI build. Upgrade Syft only after checking the official immutable release and verifying that every archive produces a non-empty SPDX 2.3 SBOM without local build paths.

Registry inspection and digest-preserving copies use the official Skopeo `v1.22.2-immutable` container pinned by its multi-platform manifest digest. The ordinary `v1.22.2` tag was rebuilt and its earlier pinned manifest became unavailable during the first RC2 attempt. The upstream immutable tag provides a retained reference; the digest still fixes the exact bytes. There is no fallback to a floating tag.

CI and release builds check that this exact image starts and reports Skopeo 1.22.2 before expensive release work. Publication and promotion repeat the check on their own runners, without mounting registry credentials, before interpreting destination lookup errors. A tool-pull failure must not be treated as an absent destination. A pin update must prove that the image is still retrievable, report the expected Skopeo version, inspect the candidate OCI index and preserve its digest through an offline copy before it enters a protected workflow.

The Dockerfile frontend and multi-architecture Go builder image are also pinned by manifest-list digest. Toolchain upgrades must update both the human-readable tag and digest, build both release architectures, and repeat the runtime-image scan.

Candidate and legacy builds use BuildKit `v0.32.2` pinned by manifest-list digest. Stable chart promotion uses ORAS `v1.3.3` from the official release archive with its exact SHA-256 verified before extraction. Upgrade either tool only after reviewing its official security advisories and immutable release, updating the release-contract checks, and repeating the two-build or digest-preserving copy proof.

## Draft audit

Before promotion:

- download and verify every checksum;
- verify the Cosign bundle and certificate identity against this repository workflow;
- verify GitHub's immutable-release attestation, file/image/chart provenance and every SPDX SBOM;
- run each CLI archive's `version` command on a representative platform;
- pull the image by digest and confirm it runs as UID/GID 65532;
- install the exact OCI chart into a disposable cluster and repeat smoke, upgrade, rollback, and uninstall;
- verify that any live-scale statement matches the reviewed profile, candidate artefacts and sanitised scale evaluation;
- confirm provider claims remain limited to their reviewed combinations and inspect, but do not fail solely on, advisory freshness warnings;
- confirm the image, chart, archive, changelog, and tag use one version;
- confirm the release contains no credentials, local paths, production identifiers, or build debris.

## Promotion and rollback

Publish the GitHub draft only after the audit passes. Repository release immutability locks the assets and associated tag at publication; the draft remains editable so the audit can finish first. Krew and Artifact Hub metadata follow only after the immutable release artefacts exist.

### Krew index update

Publishing a stable draft starts `.github/workflows/krew-index.yml` from the released tag. It asks for the `memlens` version bump on [kubernetes-sigs/krew-index](https://github.com/kubernetes-sigs/krew-index) so that no pull request is written by hand. Unlike the candidate and promotion workflows it needs no dispatch and no approval: it runs after publication, has `contents: read` and no secret, and cannot change the release, so it is not part of the protected `release` environment.

The job is skipped for prereleases. Candidate drafts published by `publish-candidate.yml` use the workflow token, which starts no workflow at all. Before anything leaves the repository, `hack/release/verify_krew_release.sh` rejects any tag that is not `vX.Y.Z`, downloads the published assets without a credential, which fails for a draft, and requires that:

- `promotion-checksums.txt` is signed by `promote.yml` at the released tag and covers `checksums.txt` and `memlens.yaml`;
- `memlens.yaml` is byte for byte what `deploy/krew/memlens.yaml.tmpl` renders with the signed checksums;
- every archive that the manifest names downloads publicly and matches the signed checksums.

The job then hands that signed `memlens.yaml` to [krew-release-bot](https://github.com/rajatjindal/krew-release-bot) as its template. The file contains no template actions, so the bot forwards it unchanged. `deploy/krew/memlens.yaml.tmpl` stays the only Krew template; do not add a `.krew.yaml`, which would be a second rendering with checksums computed outside the signed set.

krew-release-bot is a third-party client and hosted service. The client sends the tag, the repository name, the login of the maintainer who published and the manifest to `krew-release-bot.rajatjindal.com`, and that service opens the pull request from the `krew-release-bot` account. The published action only wraps a container image that it names by mutable tag, so the workflow runs the image directly, pinned by digest, and gives it no token. Update the digest by hand: read the upstream changes, then run the new image against the latest stable release with `KREW_RELEASE_BOT_WEBHOOK_URL` pointing at a local listener and confirm that the captured `processedTemplate` equals the release's `memlens.yaml`.

krew-index merges a bot pull request without a reviewer only when the diff changes nothing but the `version`, `uri` and `sha256` lines and the version moves forward. A release that also changes the description, caveats or platforms in the template still gets its pull request, but waits for a krew-index maintainer.

After publishing, confirm that the workflow run succeeded and that the pull request appeared on krew-index. Re-run a failed job only when the log shows a transient cause, such as the bot service being unavailable or an unauthenticated GitHub API rate limit. A verification failure means the published release and its signed records disagree; investigate it as a release-integrity problem and do not re-run. The manual fallback is unchanged: open the krew-index pull request by hand with the release's `memlens.yaml`.

The workflow runs from the released tag, so it first applies to the first stable release tagged after it reached `main`.

### Artifact Hub

The chart is listed at [artifacthub.io/packages/helm/kubememlens/kube-memlens](https://artifacthub.io/packages/helm/kubememlens/kube-memlens). The Artifact Hub repository `kubememlens` was registered on 26 November 2026 against `oci://ghcr.io/danushkastanley/charts/kube-memlens`, under the maintainer's Artifact Hub account. Artifact Hub reads every version tag from that registry path on its own schedule, so a release needs no extra step.

The Verified publisher label comes from [`deploy/artifacthub/artifacthub-repo.yml`](../deploy/artifacthub/artifacthub-repo.yml), which holds only the repository ID. It was pushed once to the registry's special `artifacthub.io` tag and does not need pushing again unless the ID changes. To push it, log in to `ghcr.io` with package write access and run [oras](https://oras.land) from `deploy/artifacthub`, with the media types from the [Artifact Hub OCI instructions](https://artifacthub.io/docs/topics/repositories/helm-charts/):

```sh
oras push \
  ghcr.io/danushkastanley/charts/kube-memlens:artifacthub.io \
  --config /dev/null:application/vnd.cncf.artifacthub.config.v1+yaml \
  artifacthub-repo.yml:application/vnd.cncf.artifacthub.repository-metadata.layer.v1.yaml
```

The file has no `owners` list. Artifact Hub uses that list only to claim a repository from another account, and it would publish a contact email. The chart package includes a chart-local README and version-aligned `artifacthub.io/images` metadata so the indexed package can resolve its installation documentation and release image.

### Homebrew tap

macOS and Linux users can install the plugin from the tap [danushkastanley/homebrew-tap](https://github.com/danushkastanley/homebrew-tap). A release needs no step here. The tap's `Update formula` workflow checks for a new stable release every four hours and rewrites `Formula/kubectl-memlens.rb`. It trusts a hash only through the release's signatures: cosign must verify `promotion-checksums.txt` against the promotion workflow of that tag, that record must cover `checksums.txt`, and the four archive hashes come from there. It uses only the tap repository's own workflow token; this repository holds no credential for it.

The tap's `Tests` workflow installs the formula on macOS and Linux runners, runs its test, and fails if the committed formula is not what the signed release renders to. An update is committed before those tests run for it, so a red `Tests` badge on the tap after a release means the new formula should be reverted there.

### Scoop bucket

Windows users can install the plugin from the Scoop bucket [danushkastanley/scoop-bucket](https://github.com/danushkastanley/scoop-bucket). A release needs no step here either: the bucket's `Excavator` workflow checks for a new stable release every four hours and rewrites its manifest with the new version, the two Windows archive addresses and their hashes from that release's `checksums.txt`. It uses only the bucket repository's own workflow token; this repository holds no credential for it.

The bucket's `Install test` workflow installs the plugin on a Windows runner and fails if a forced update does not rebuild the committed manifest. A change to the Windows archive names or to the format of `checksums.txt` therefore breaks that test, not users. After publishing, confirm that the tap's formula and the bucket's manifest moved to the new version within a few hours. GitHub pauses scheduled workflows in a repository with no activity for 60 days, and both repositories change only when a release does; if either has not moved, check that its scheduled workflow is still enabled on its Actions tab, or run it by hand.

### Published artefacts are never replaced

Do not replace artefacts for an existing version. The workflow has no `--clobber` or post-creation upload path and stops when any release, image tag or chart version already exists. A draft can be created only after signed packages pass clean-consumer verification. GitHub draft creation starts with the title `INCOMPLETE publication`; the workflow changes it to the final version only after every asset upload succeeds. Cancellation or a failed API call therefore cannot leave a normal-looking partial draft. Any package published before an earlier failure reserves that version; inspect the external state and fix forward with a new version. If a release is defective, document the issue, mark it appropriately, and provide an explicit Helm rollback revision or prior exact version. Revoke or remove a compromised artefact only as part of a documented security response.
