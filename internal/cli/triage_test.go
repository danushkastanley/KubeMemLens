package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/client"
	"github.com/danushkastanley/kube-memlens/internal/collector"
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
