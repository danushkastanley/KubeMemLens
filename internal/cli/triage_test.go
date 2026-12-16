package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/client"
	"github.com/danushkastanley/kube-memlens/internal/collector"
	"github.com/danushkastanley/kube-memlens/internal/model"
	"github.com/danushkastanley/kube-memlens/internal/output"
)

type triageDocument struct {
	Kind     string          `json:"kind"`
	Coverage output.Coverage `json:"coverage"`
	Data     struct {
		Code     string            `json:"code"`
		Findings []json.RawMessage `json:"findings"`
	} `json:"data"`
}

// A caller without access gets an Error document on stdout, in place of a
// report, and the access exit status, so a script or agent can tell "fix
// access" from "wait and retry" (ADR 0034, sections 4 and 5).
func TestTriageWithoutAccessWritesAnErrorDocumentAndExitsThree(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(server.Close)
	var stdout, stderr bytes.Buffer
	root := NewRootCommand(&stdout, &stderr)
	root.SetArgs([]string{"triage", "--connect-mode=kubernetes-api", "--kubeconfig", kubeconfigWithNamespace(t, server.URL, ""), "-n", "payments", "-o", "json"})

	err := root.Execute()

	var exitErr *output.ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitAccess {
		t.Fatalf("error = %v, want an exit status of %d", err, output.ExitAccess)
	}
	var doc triageDocument
	if decodeErr := json.Unmarshal(stdout.Bytes(), &doc); decodeErr != nil {
		t.Fatalf("stdout is not one JSON document: %v\n%s", decodeErr, stdout.String())
	}
	if doc.Kind != output.KindError || doc.Data.Code != output.CodeForbidden {
		t.Fatalf("document = %+v, want kind Error with code forbidden", doc)
	}
}

// --request-timeout is a flag of every command, checked before the command
// runs. On triage a value outside its range is still a mistake in the command
// line: exit status 2 and an Error document, not an internal failure
// (ADR 0034, section 4).
func TestTriageWithARequestTimeoutOutOfRangeIsAnInvalidArgument(t *testing.T) {
	var stdout, stderr bytes.Buffer
	root := NewRootCommand(&stdout, &stderr)
	root.SetArgs([]string{"triage", "--request-timeout", "0s", "-n", "payments", "-o", "json"})

	err := root.Execute()

	var exitErr *output.ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitUsage {
		t.Fatalf("error = %v, want an exit status of %d", err, output.ExitUsage)
	}
	if !strings.Contains(err.Error(), "--request-timeout must be between 1s and 5m0s, got 0s") {
		t.Fatalf("error = %v, want the message that names the range and the value", err)
	}
	var doc triageDocument
	if decodeErr := json.Unmarshal(stdout.Bytes(), &doc); decodeErr != nil {
		t.Fatalf("stdout is not one JSON document: %v\n%s", decodeErr, stdout.String())
	}
	if doc.Kind != output.KindError || doc.Data.Code != output.CodeInvalidArgument {
		t.Fatalf("document = %+v, want kind Error with code invalid-argument", doc)
	}
}

// An empty namespace and an agent that stopped reporting look the same, so no
// Pods is never reported as complete coverage, and it is not a failure.
func TestTriageWithNoPodsReportsUnknownCoverage(t *testing.T) {
	server := httptest.NewServer(collector.NewReadHandlerWithOptions(collector.NewStore(), collector.DefaultHandlerOptions(time.Minute)))
	t.Cleanup(server.Close)
	var stdout bytes.Buffer
	command := newTriageCommand(func() client.Options {
		return client.Options{Mode: client.ConnectionModeHTTP, CollectorURL: server.URL}
	})
	command.SetOut(&stdout)
	command.SetArgs([]string{"-n", "payments", "-o", "json"})

	if err := command.Execute(); err != nil {
		t.Fatalf("triage of an empty namespace failed: %v", err)
	}
	var doc triageDocument
	if err := json.Unmarshal(stdout.Bytes(), &doc); err != nil {
		t.Fatalf("stdout is not one JSON document: %v\n%s", err, stdout.String())
	}
	if doc.Kind != "TriageReport" || doc.Coverage.Completeness != output.Unknown || len(doc.Coverage.Reasons) != 1 || doc.Coverage.Reasons[0] != "no-pods-observed" {
		t.Fatalf("document = %+v, want TriageReport with unknown coverage and no-pods-observed", doc)
	}
}

// A capture is triaged as it stood when it was taken: a container OOM-killed
// two minutes before a capture from last year is still the top finding, and
// no live follow-up command is offered for a cluster that may not be this one.
func TestTriageFromACaptureJudgesItAtTheCaptureClock(t *testing.T) {
	captured := time.Date(2025, time.June, 3, 14, 0, 0, 0, time.UTC)
	pod := api.PodSnapshot{Namespace: "payments", PodName: "worker-0", PodUID: "uid-worker-0", NodeName: "node-a", CapturedAt: captured,
		Freshness: api.EvidenceFreshnessFresh, Memory: model.MemoryBreakdown{TotalBytes: 60 << 20, AnonBytes: 50 << 20},
		Context: api.PodContext{LastTerminationKnown: true, LastTerminationReason: "OOMKilled", LastTerminationFinishedAt: captured.Add(-2 * time.Minute)}}
	encoded, err := json.Marshal(api.IncidentBundle{SchemaVersion: 1, CapturedAt: captured, ToolVersion: "fixture", Pods: []api.PodSnapshot{pod}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "incident.json")
	if err := os.WriteFile(path, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout bytes.Buffer
	command := newTriageCommand(func() client.Options { return client.Options{} })
	command.SetOut(&stdout)
	command.SetArgs([]string{"--from", path, "-o", "json", "--detail", "full"})

	if err := command.Execute(); err != nil {
		t.Fatalf("triage --from failed: %v", err)
	}
	var doc struct {
		Source string `json:"source"`
		Data   struct {
			Findings []struct {
				Diagnosis    string   `json:"diagnosis"`
				NextCommands []string `json:"nextCommands"`
				Explanation  struct {
					Finding struct {
						Diagnosis string `json:"diagnosis"`
					} `json:"finding"`
				} `json:"explanation"`
			} `json:"findings"`
		} `json:"data"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &doc); err != nil {
		t.Fatalf("stdout is not one JSON document: %v\n%s", err, stdout.String())
	}
	if doc.Source != string(output.SourceReplay) || len(doc.Data.Findings) != 1 || doc.Data.Findings[0].Diagnosis != "oom-risk" {
		t.Fatalf("document = %+v, want one oom-risk finding from a replay source", doc)
	}
	// The full explanation is judged at the same clock as the finding.
	if got := doc.Data.Findings[0].Explanation.Finding.Diagnosis; got != "oom-risk" {
		t.Fatalf("explanation diagnosis = %q, want oom-risk at the capture's clock", got)
	}
	if len(doc.Data.Findings[0].NextCommands) != 0 {
		t.Fatalf("next commands = %v, want none for a capture", doc.Data.Findings[0].NextCommands)
	}
}
