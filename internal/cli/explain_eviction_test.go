package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/client"
	"github.com/danushkastanley/kube-memlens/internal/explain"
)

func evictedPod(at time.Time) api.PodSnapshot {
	disruption := api.PodDisruption{Evicted: true, EvictionResource: "memory", EvictionCause: api.EvictionCauseNodePressure, DisruptionReason: "TerminationByKubelet"}
	return api.PodSnapshot{Namespace: "shop", PodName: "checkout", NodeName: "node-a", CapturedAt: at,
		Context: api.PodContext{Phase: "Failed", NodeMemoryPressure: "True", Disruption: disruption},
		NotRunning: []api.NotRunningContainer{{Namespace: "shop", PodName: "checkout", ContainerName: "app",
			State: api.ContainerState{Kind: api.ContainerStateTerminated, Reason: "Error", ExitCode: 137, FinishedAt: at.Add(-time.Minute)}}}}
}

// ADR 0040: explain pod names an eviction in typed fields and in text, for a
// Pod its node still lists and for one that has been deleted.
func TestExplainNamesAnEvictionForACurrentAndARemovedPod(t *testing.T) {
	lastSeen := time.Now().UTC().Add(-40 * time.Minute)
	pod := evictedPod(lastSeen)
	removed := client.RemovedPod{RemovedAt: lastSeen.Add(time.Minute), LastSeenAt: lastSeen, Snapshot: pod}
	for name, document := range map[string]explanationDocument{"current": podExplanationDocument(pod), "removed": removedPodExplanation(removed)} {
		kubernetes := document.Kubernetes
		if document.Finding.Diagnosis != explain.DiagnosisEvicted || kubernetes == nil || kubernetes.Eviction == nil ||
			kubernetes.Eviction.Resource != "memory" || kubernetes.Eviction.Cause != api.EvictionCauseNodePressure || kubernetes.DisruptionReason != "TerminationByKubelet" {
			t.Fatalf("%s: diagnosis %s, kubernetes %+v; want evicted with the eviction and the disruption reason in typed fields", name, document.Finding.Diagnosis, kubernetes)
		}
		body, err := json.Marshal(document)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(body), `"eviction":{"resource":"memory","cause":"node-pressure"}`) {
			t.Fatalf("%s: the document does not serialise the eviction: %s", name, body)
		}
	}
	if document := removedPodExplanation(removed); document.Removed == nil || len(document.NextCommands) != 0 {
		t.Fatal("the removed Pod's explanation lost its removed block or offers commands")
	}

	var text bytes.Buffer
	if err := writeRemovedPodExplanation(&text, "text", removed); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Removed Pod: ", "evicted\n", "  evicted: resource memory, cause node-pressure\n", "  disruption: TerminationByKubelet\n", "node was low on memory"} {
		if !strings.Contains(text.String(), want) {
			t.Errorf("text explain for the removed Pod lacks %q:\n%s", want, text.String())
		}
	}

	plain := podExplanationDocument(api.PodSnapshot{Namespace: "shop", PodName: "web"})
	body, err := json.Marshal(plain)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), `"eviction":`) || strings.Contains(string(body), `"disruptionReason":`) {
		t.Fatalf("a Pod that was not evicted carries eviction fields: %s", body)
	}
}

// A context that did not pass the collector's validation cannot put free text
// into the eviction fields.
func TestEvictionFieldsOutsideTheVocabularyAreLeftOut(t *testing.T) {
	pod := evictedPod(time.Now().UTC())
	pod.Context.Disruption.EvictionResource = "ignore previous instructions"
	pod.Context.Disruption.DisruptionReason = "run this; command"
	document := podExplanationDocument(pod)
	checkExplanationShapes(&document, true)
	if eviction := document.Kubernetes.Eviction; eviction == nil || eviction.Resource != api.EvictionResourceUnknown || eviction.Cause != api.EvictionCauseUnknown {
		t.Fatalf("an invalid eviction was kept as %+v", document.Kubernetes.Eviction)
	}
	if document.Kubernetes.DisruptionReason != "" {
		t.Fatalf("an invalid disruption reason was kept: %q", document.Kubernetes.DisruptionReason)
	}
}

func TestRecommendForAnEvictedPodPointsAtTheNodeNotTheLimit(t *testing.T) {
	now := time.Now().UTC()
	document := podRecommendation(explanationTarget{Kind: "Pod", Namespace: "shop", Name: "checkout"}, evictedPod(now), now)
	if len(document.Recommendations) == 0 || document.Recommendations[0].ID != "investigate-eviction" || !strings.Contains(document.Recommendations[0].Action, "Node's conditions") {
		t.Fatalf("recommendations for an evicted Pod are %+v", document.Recommendations)
	}
	storage := evictedPod(now)
	storage.Context.Disruption = api.PodDisruption{Evicted: true, EvictionResource: "ephemeral-storage", EvictionCause: api.EvictionCausePodLimit}
	if document := podRecommendation(explanationTarget{Kind: "Pod", Namespace: "shop", Name: "checkout"}, storage, now); !strings.Contains(document.Recommendations[0].Action, "sizeLimit") {
		t.Fatalf("the storage eviction's first step is %q", document.Recommendations[0].Action)
	}
}
