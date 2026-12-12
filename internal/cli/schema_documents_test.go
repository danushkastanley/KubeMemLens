package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/capability"
	"github.com/danushkastanley/kube-memlens/internal/client"
	"github.com/danushkastanley/kube-memlens/internal/mcpserver"
	"github.com/danushkastanley/kube-memlens/internal/memoryhistory"
	"github.com/danushkastanley/kube-memlens/internal/model"
	"github.com/danushkastanley/kube-memlens/internal/observation"
	"github.com/danushkastanley/kube-memlens/internal/output"
	"github.com/danushkastanley/kube-memlens/internal/triage"
	"github.com/danushkastanley/kube-memlens/schemas"
)

// writtenDocument is one document as a command or tool wrote it.
type writtenDocument struct {
	from    string
	encoded []byte
}

func toolDocument(t *testing.T, from string, document any) writtenDocument {
	t.Helper()
	encoded, err := json.Marshal(document)
	if err != nil {
		t.Fatalf("%s: %v", from, err)
	}
	return writtenDocument{from, encoded}
}

func commandDocument(t *testing.T, kubeconfig string, args ...string) writtenDocument {
	t.Helper()
	var stdout, stderr bytes.Buffer
	root := NewRootCommand(&stdout, &stderr)
	if kubeconfig != "" {
		args = append(args, "--connect-mode=kubernetes-api", "--mode=deep", "--kubeconfig", kubeconfig)
	}
	root.SetArgs(append(args, "-o", "json"))
	_ = root.Execute() // A refused request still writes a document: the Error.
	return writtenDocument{"kubectl memlens " + strings.Join(args, " "), stdout.Bytes()}
}

// writtenDocuments runs every command and tool that writes an ADR 0034
// document, once for each data schema version it can write.
func writtenDocuments(t *testing.T) []writtenDocument {
	t.Helper()
	ctx, now := context.Background(), time.Now().UTC()
	session, kubeconfig := testMCPSession(t)
	scope := output.Scope{Namespace: "payments"}

	capture := filepath.Join(t.TempDir(), "incident.json")
	captured := api.PodSnapshot{Namespace: "payments", PodName: "worker-0", NodeName: "node-a", CapturedAt: now, Freshness: api.EvidenceFreshnessFresh,
		Memory:  model.MemoryBreakdown{TotalBytes: 60 << 20, AnonBytes: 50 << 20},
		Context: api.PodContext{LastTerminationKnown: true, LastTerminationReason: "OOMKilled", LastTerminationFinishedAt: now.Add(-2 * time.Minute)}}
	bundle, err := json.Marshal(api.IncidentBundle{SchemaVersion: 1, CapturedAt: now, ToolVersion: "fixture", Pods: []api.PodSnapshot{captured}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(capture, bundle, 0o600); err != nil {
		t.Fatal(err)
	}

	workingSet := uint64(95 << 20)
	observed := observation.Pod{Namespace: "payments", Name: "api-7f9c4", NodeName: "node-a", WorkingSet: observation.WorkingSet{Bytes: &workingSet},
		Containers: []observation.Container{{Name: "api", WorkingSet: observation.WorkingSet{Bytes: &workingSet}}}}
	batch := observation.Batch{Mode: capability.Restricted, Pods: []observation.Pod{observed}}
	restricted := client.EvidenceSession{Plan: capability.Selection{Mode: capability.Restricted, Completeness: capability.Complete}, Observations: fixedObservations{batch}}
	target := explanationTarget{Kind: "Pod", Namespace: "payments", Name: "api-7f9c4"}
	restrictedExplanationDoc, err := restrictedDocument(ctx, restricted, target, capability.PodScope, scope, restrictedExplain)
	if err != nil {
		t.Fatal(err)
	}
	restrictedRecommendation, err := restrictedDocument(ctx, restricted, target, capability.PodScope, scope, restrictedRecommend)
	if err != nil {
		t.Fatal(err)
	}
	flags := triageFlags{namespace: "payments", minSeverity: "info", groupBy: string(triage.GroupByPod), detail: "summary", output: "json", limit: triage.DefaultLimit}
	restrictedTriageOutcome, failure := composeTriage(flags, triage.BuildRestricted(batch, triage.Options{Namespace: "payments", MinSeverity: "info",
		GroupBy: triage.GroupByPod, Limit: triage.DefaultLimit, StaleAfter: triageStaleAfter}, now),
		triageSource{source: output.SourceRestricted, scope: scope, coverage: restrictedCoverage(batch, triage.Summary{}), clock: now})
	if failure != nil {
		t.Fatal(failure.cause)
	}

	// One Pod for each deep explanation version: plain evidence, evidence
	// first written at version 6, and a Pod with no running container.
	plain := api.PodSnapshot{Namespace: "payments", PodName: "plain-0", CapturedAt: now, Freshness: api.EvidenceFreshnessFresh, Completeness: api.EvidenceComplete,
		Memory:     model.MemoryBreakdown{TotalBytes: 40 << 20, AnonBytes: 30 << 20},
		Containers: []api.ContainerSnapshot{{ContainerName: "app", CapturedAt: now, Memory: model.MemoryBreakdown{TotalBytes: 40 << 20, AnonBytes: 30 << 20}}}}
	zswapped := plain
	zswapped.PodName, zswapped.Memory.Zswap = "zswapped-0", model.Zswap{Known: true, PoolBytes: 1 << 20, SwappedBytes: 4 << 20}
	crashing := api.PodSnapshot{Namespace: "payments", PodName: "crashing-0", CapturedAt: now, Freshness: api.EvidenceFreshnessFresh, Completeness: api.EvidenceComplete,
		Context: api.PodContext{RestartCount: 5},
		NotRunning: []api.NotRunningContainer{{ContainerName: "app", State: api.ContainerState{Kind: api.ContainerStateWaiting, Reason: "CrashLoopBackOff"},
			Context: api.ContainerContext{RestartCount: 5}}}}

	documents := []writtenDocument{
		commandDocument(t, kubeconfig, "triage", "-n", "payments", "--min-severity", "info"),
		commandDocument(t, kubeconfig, "triage", "-n", "payments", "--workload", "not-a-kind-and-name"),
		commandDocument(t, "", "triage", "--from", capture, "--detail", "full"),
		toolDocument(t, "restricted triage", restrictedTriageOutcome.document),
		toolDocument(t, "memlens_explain for a Pod without deep access", restrictedExplanationDoc),
		toolDocument(t, "memlens_recommend for a Pod without deep access", restrictedRecommendation),
		toolDocument(t, "memlens_compare", comparisonDocument(generatedReplicaReport(t, 1), memoryhistory.Request{}, scope)),
	}
	for _, pod := range []api.PodSnapshot{plain, zswapped, crashing} {
		explanation := podExplanationDocument(pod)
		documents = append(documents, toolDocument(t, "memlens_explain for Pod "+pod.PodName, deepDocument(kindExplanation, now, scope, explanation, []api.PodSnapshot{pod})))
	}
	documents = append(documents,
		toolDocument(t, "memlens_triage", first(session.triage(ctx, mcpserver.TriageInput{Namespace: "payments", MinSeverity: "info", Detail: "full"}))),
		toolDocument(t, "memlens_explain for a Pod", first(session.explain(ctx, mcpserver.ExplainInput{Kind: "pod", Name: "api-7f9c4"}))),
		toolDocument(t, "memlens_explain for a workload", first(session.explain(ctx, mcpserver.ExplainInput{Kind: "workload", Name: "deployment/api", Namespace: "payments"}))),
		toolDocument(t, "memlens_explain for a Pod that is not there", first(session.explain(ctx, mcpserver.ExplainInput{Kind: "pod", Name: "gone-1234"}))),
		toolDocument(t, "memlens_recommend for a Pod", first(session.recommend(ctx, mcpserver.RecommendInput{Kind: "pod", Name: "api-7f9c4"}))),
		toolDocument(t, "memlens_recommend for a workload", first(session.recommend(ctx, mcpserver.RecommendInput{Kind: "workload", Name: "deployment/api", Namespace: "payments"}))),
		toolDocument(t, "memlens_status", first(session.status(ctx, mcpserver.StatusInput{Namespace: "payments"}))),
		toolDocument(t, "memlens_history for a Pod", first(session.history(ctx, mcpserver.HistoryInput{Kind: "pod", Name: "api-7f9c4"}))),
		toolDocument(t, "memlens_history from Prometheus", first(session.history(ctx, mcpserver.HistoryInput{Kind: "pod", Name: "api-7f9c4", Source: "prometheus"}))),
	)
	return documents
}

func first(document any, _ bool) any { return document }

// Every document a command or tool writes matches the schema published for
// its kind and data schema version, and every published schema describes a
// document written here: a schema nothing is checked against proves nothing.
func TestEveryWrittenDocumentMatchesItsPublishedSchema(t *testing.T) {
	checked := map[string]string{}
	for _, document := range writtenDocuments(t) {
		if err := schemas.Validate(document.encoded); err != nil {
			t.Errorf("%s wrote a document that does not match its published schema: %v", document.from, err)
			continue
		}
		if err := schemas.ValidateEnvelope(document.encoded); err != nil {
			t.Errorf("%s wrote a document whose envelope does not match the published envelope: %v", document.from, err)
			continue
		}
		var head struct {
			Kind string `json:"kind"`
			Data struct {
				SchemaVersion int `json:"schemaVersion"`
			} `json:"data"`
		}
		if err := json.Unmarshal(document.encoded, &head); err != nil {
			t.Fatal(err)
		}
		checked[schemas.FileName(head.Kind, head.Data.SchemaVersion)] = document.from
		checked[schemas.FileName(schemas.Envelope, schemas.EnvelopeVersion)] = document.from
	}
	for _, entry := range schemas.List() {
		if checked[entry.File] == "" {
			t.Errorf("schemas/%s was checked against no document: add a command or tool call that writes %s with data.schemaVersion %d to writtenDocuments",
				entry.File, entry.Kind, entry.SchemaVersion)
		}
	}
}

// The check is only worth its run time if a wrong document fails it with the
// path that is wrong. Each break is a change a consumer would trip over.
func TestAWrongDocumentFailsWithThePathThatIsWrong(t *testing.T) {
	doc := output.New(triage.Kind, time.Now(), output.SourceDeep, output.Scope{Namespace: "payments"},
		triage.Report{SchemaVersion: 1, Findings: []triage.Finding{}, Summary: triage.Summary{FindingsBySeverity: map[string]int{}, NotListedByDiagnosis: map[string]int{}}})
	encoded, err := output.Encode(doc, "json")
	if err != nil {
		t.Fatal(err)
	}
	if err := schemas.Validate(encoded); err != nil {
		t.Fatalf("the unbroken document does not validate, so the breaks below prove nothing: %v", err)
	}
	for name, broken := range map[string]struct {
		edit func(document map[string]any)
		path string
	}{
		"a count written as text":      {func(d map[string]any) { d["data"].(map[string]any)["summary"].(map[string]any)["podsSeen"] = "12" }, "podsSeen"},
		"a required field left out":    {func(d map[string]any) { delete(d["data"].(map[string]any), "findings") }, "findings"},
		"a source the contract lacks":  {func(d map[string]any) { d["source"] = "guess" }, "source"},
		"warnings written as one text": {func(d map[string]any) { d["warnings"] = "none" }, "warnings"},
	} {
		var document map[string]any
		if err := json.Unmarshal(encoded, &document); err != nil {
			t.Fatal(err)
		}
		broken.edit(document)
		changed, err := json.Marshal(document)
		if err != nil {
			t.Fatal(err)
		}
		if err := schemas.Validate(changed); err == nil || !strings.Contains(err.Error(), broken.path) {
			t.Errorf("%s: got %v, want an error naming %s", name, err, broken.path)
		}
	}
	unknown := fmt.Sprintf(`{"apiVersion":%q,"kind":"TriageReport","data":{"schemaVersion":99}}`, output.APIVersion)
	if err := schemas.Validate([]byte(unknown)); err == nil || !strings.Contains(err.Error(), "TriageReport") || !strings.Contains(err.Error(), "99") {
		t.Errorf("a version with no published schema: got %v, want an error naming the kind and version", err)
	}
	// A consumer that does not know a kind can still check its envelope.
	for coverage, wanted := range map[string]bool{`"coverage":{"completeness":"unknown","freshness":"unknown"},`: true, ``: false} {
		later := fmt.Sprintf(`{"apiVersion":%q,"kind":"AddedLater","generatedAt":"2026-12-12T00:00:00Z","source":"deep","scope":{},%s"warnings":[],"truncated":false,"data":{"schemaVersion":1}}`,
			output.APIVersion, coverage)
		if err := schemas.ValidateEnvelope([]byte(later)); (err == nil) != wanted || !wanted && !strings.Contains(err.Error(), "coverage") {
			t.Errorf("the envelope of a kind added later, with coverage %t: got %v", wanted, err)
		}
	}
	// Additive changes stay in the same version, so a field a consumer does
	// not know must not fail (ADR 0034, section 2).
	var document map[string]any
	if err := json.Unmarshal(encoded, &document); err != nil {
		t.Fatal(err)
	}
	document["addedLater"], document["data"].(map[string]any)["addedLater"] = true, true
	added, _ := json.Marshal(document)
	if err := schemas.Validate(added); err != nil {
		t.Errorf("a document with fields added later must still validate: %v", err)
	}
}
