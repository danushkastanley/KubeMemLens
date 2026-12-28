.PHONY: check-incident-session-contract check-trace-release check-recommendation-evaluation check-replica-contract check-memory-history-contract check-trace-preflight check-trace-qualification check-trace-worker test schemas coverage test-race test-race-coverage build run-sample-top run-sample-explain fmt fmt-check check-support-contract check-scale-contract check-provider-contract check-terminal-contract check-release-contract check-community-contract check-community-settings vet vuln check e2e-kind verify-auth-architecture-kind verify-authenticated-ingestion-kind verify-tenant-scoped-reads-kind verify-tenant-isolation-kind verify-scale-capacity qualify-cluster soak-live-density

VERSION ?= dev
COMMIT ?= unknown
BUILD_DATE ?= unknown
LDFLAGS = -s -w \
	-X github.com/danushkastanley/kube-memlens/internal/buildinfo.Version=$(VERSION) \
	-X github.com/danushkastanley/kube-memlens/internal/buildinfo.Commit=$(COMMIT) \
	-X github.com/danushkastanley/kube-memlens/internal/buildinfo.BuildDate=$(BUILD_DATE)

test:
	go test ./...

# Regenerate schemas/ from the types the output documents are encoded from.
schemas:
	UPDATE_SCHEMAS=1 go test ./internal/cli/ -run TestPublishedSchemasMatchTheDocumentTypes -count=1

coverage:
	go test -covermode=atomic -coverprofile=coverage.out ./...
	go tool cover -func=coverage.out

# One race-enabled pass that also writes the coverage profile. CI's "Go tests"
# job runs these two commands itself; keep the two in step.
test-race-coverage:
	go test -race -covermode=atomic -coverprofile=coverage.out ./...
	go tool cover -func=coverage.out

test-race:
	go test -race ./...

build:
	go build -trimpath -ldflags "$(LDFLAGS)" ./cmd/...

run-sample-top:
	go run ./cmd/kubectl-memlens sample top

run-sample-explain:
	go run ./cmd/kubectl-memlens sample explain cache-heavy

fmt:
	python3 hack/format_go.py --write

fmt-check:
	python3 hack/test_format_go.py
	python3 hack/format_go.py

vet:
	go vet ./...

check-support-contract:
	hack/check-support-contract.sh

.PHONY: check-agent-evaluation
check-agent-evaluation:
	python3 hack/agent-evaluation/test_check_scenarios.py
	python3 hack/agent-evaluation/test_grade.py
	python3 hack/agent-evaluation/test_run.py
	go test ./hack/agent-evaluation/...
	python3 hack/agent-evaluation/check_scenarios.py

check-scale-contract:
	python3 -m unittest discover -s hack/scale-profiles -p 'test_*.py'
	python3 hack/test_observe_kind_telemetry.py
	hack/test-density-libraries.sh
	hack/verify-scale-capacity.sh

check-provider-contract:
	python3 hack/test_provider_network.py
	python3 -m unittest discover -s hack/volume-qualification -p 'test_*.py'
	hack/test-node-context-contract.sh
	hack/test-topology-contract.sh
	hack/test-volume-context-contract.sh
	python3 -m unittest discover -s hack/node-qualification -p 'test_*.py'
	python3 -m unittest discover -s hack/provider-profiles -p 'test_*.py'
	python3 -m unittest discover -s hack/provider-inventory -p 'test_*.py'
	python3 -m unittest discover -s hack/restricted-providers -p 'test_*.py'
	python3 hack/test_verify_chart_archive.py
	hack/test-provider-evidence.sh
	hack/test-provider-cleanup.sh
	hack/verify-provider-chart.sh

check-terminal-contract:
	python3 -m unittest discover -s hack/terminal-qualification -p 'test_*.py'
	@for bundle in docs/qualification-results/terminal-runtime-*; do \
		[ -d "$$bundle" ] || continue; \
		python3 hack/terminal-qualification/validate_evidence.py "$$bundle"; \
	done
	@output=$$(mktemp); \
		if hack/qualify-linux-terminals.sh >"$$output" 2>&1; then \
			echo "Linux terminal qualification ran without explicit acknowledgement"; \
			exit 1; \
		fi; \
		grep -q 'TERMINAL_LINUX_ACKNOWLEDGE' "$$output"; \
		rm -f "$$output"

check-release-contract:
	hack/release/test_check_skopeo.sh
	python3 -m unittest discover -s hack/release -p 'test_*.py'
	hack/release/test_create_draft.sh
	hack/release/test_publish_candidate_draft.sh
	hack/release/test_publish_candidate_resume.sh
	hack/release/test_resume_draft.sh
	hack/release/test_validate_candidate_manifest.sh
	hack/release/test_validate_tag.sh
	hack/release/test_verify_archive_schemas.sh
	hack/release/test_verify_krew_release.sh
	hack/check-release-contract.sh

check-community-contract:
	hack/check-community-contract.sh

check-community-settings:
	hack/community/check_repository_settings.sh

vuln:
	go run golang.org/x/vuln/cmd/govulncheck@v1.7.0 ./...

# Gates every pull request. Vet, the vulnerability scan and both cross-builds
# still cover every package, harnesses included; hack/trace_packages.py names
# the packages whose tests run here. test_pending_path.py stays here because it
# compiles the shipped programmes/filecache/files.bpf.c.
check-trace-preflight:
	go -C extensions/trace mod verify
	python3 hack/trace_packages.py check
	go -C extensions/trace test -race $$(python3 hack/trace_packages.py preflight)
	go -C extensions/trace vet ./...
	go -C extensions/trace run golang.org/x/vuln/cmd/govulncheck@v1.7.0 ./...
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go -C extensions/trace build ./...
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go -C extensions/trace build ./...
	python3 -m unittest discover -s extensions/trace/kubernetes -p 'test_*.py'
	python3 extensions/trace/qualification/filecache/test_pending_path.py

# The qualification harnesses (ADR 0031): run by
# .github/workflows/trace-qualification.yml when their paths change and weekly,
# not on every pull request.
check-trace-qualification:
	python3 hack/trace_packages.py check
	go -C extensions/trace test -race $$(python3 hack/trace_packages.py qualification)
	python3 -m unittest discover -s extensions/trace/qualification/isolation -p 'test_*.py'
	python3 -m unittest discover -s hack/ebpf-qualification -p 'test_*.py'
	python3 -m unittest discover -s hack/ebpf-active-qualification -p 'test_*.py'
	python3 -m unittest discover -s extensions/trace/qualification/filecache -p 'test_*observation.py'
	python3 -m unittest discover -s extensions/trace/qualification/filecache -p 'test_*series.py'

check-trace-worker:
	python3 -m unittest discover -s extensions/trace/worker -p 'test_*.py'
	python3 extensions/trace/worker/prepare_sdk.py
	go -C extensions/trace/worker mod verify
	python3 extensions/trace/worker/worker_dependencies.py
	go -C extensions/trace/worker test -race ./...
	go -C extensions/trace/worker vet ./...
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go -C extensions/trace/worker build ./...
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go -C extensions/trace/worker build ./...

# The full local gate: what CI runs on a pull request, apart from the kind
# lanes. The Go tests run once, with the race detector and coverage together.
check: check-incident-session-contract check-memory-history-contract check-replica-contract check-trace-release check-trace-chart-contract check-recommendation-evaluation check-trace-preflight check-trace-qualification check-trace-worker fmt-check check-support-contract check-scale-contract check-provider-contract check-terminal-contract check-release-contract check-community-contract test-race-coverage vet vuln build

e2e-kind:
	hack/e2e-kind.sh

verify-auth-architecture-kind:
	hack/verify-auth-architecture-kind.sh

verify-authenticated-ingestion-kind:
	hack/verify-authenticated-ingestion-kind.sh

verify-tenant-scoped-reads-kind:
	hack/verify-tenant-scoped-reads-kind.sh

verify-tenant-isolation-kind:
	hack/verify-tenant-isolation-kind.sh

verify-scale-capacity:
	hack/verify-scale-capacity.sh

qualify-cluster:
	hack/qualify-cluster.sh

soak-live-density:
	hack/soak-live-density.sh

.PHONY: check-trace-chart-contract
check-trace-chart-contract:
	hack/test-trace-chart-contract.sh

check-memory-history-contract:
	hack/test-memory-history-contract.sh

check-replica-contract:
	hack/test-replica-contract.sh
	hack/test-chart-value-guards.sh

check-recommendation-evaluation:
	go test ./hack/recommend-evaluation
	python3 -m unittest discover -s hack/recommend-evaluation -p 'test_*.py'
	go run ./hack/recommend-evaluation

check-trace-release:
	python3 -m unittest discover -s hack/trace-release -p 'test_*.py'

check-incident-session-contract:
	hack/test-incident-session-contract.sh
