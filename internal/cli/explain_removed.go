package cli

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/client"
)

// removedEvidence marks an explanation as the last recorded state of a Pod
// that no node reports any more (ADR 0038). Nothing in it is a current value.
type removedEvidence struct {
	RemovedAt  time.Time `json:"removedAt"`
	LastSeenAt time.Time `json:"lastSeenAt"`
}

// readRemovedPod asks for the removed Pod after an ordinary read found none.
// The second result is false when the connection cannot ask or nothing is
// held, and the caller then reports the original not-found error.
func readRemovedPod(ctx context.Context, reader client.SnapshotReader, namespace, name string) (client.RemovedPod, bool) {
	source, ok := reader.(client.RemovedPodReader)
	if !ok {
		return client.RemovedPod{}, false
	}
	removed, err := source.RemovedPod(ctx, namespace, name)
	return removed, err == nil
}

// readPodOrRemoved reads a Pod and, when no node reports it, the removed
// record of it. The second result is nil for a current Pod. The original
// not-found error is returned when nothing is held either.
func readPodOrRemoved(ctx context.Context, reader client.SnapshotReader, namespace, name string) (api.PodSnapshot, *client.RemovedPod, error) {
	pod, err := readPod(ctx, reader, namespace, name)
	if client.IsNotFound(err) {
		if removed, found := readRemovedPod(ctx, reader, namespace, name); found {
			return removed.Snapshot, &removed, nil
		}
	}
	return pod, nil, err
}

func removedEvidenceOf(removed client.RemovedPod) *removedEvidence {
	return &removedEvidence{RemovedAt: removed.RemovedAt.UTC(), LastSeenAt: removed.LastSeenAt.UTC()}
}

// removedPodExplanation is the explanation of a removed Pod. The Pod is
// judged at the moment it was last seen, so that an OOM kill that was recent
// then is not aged by the time since, and no command is offered for a Pod
// that no longer exists.
func removedPodExplanation(removed client.RemovedPod) explanationDocument {
	document := podExplanationDocumentAt(removed.Snapshot, removed.LastSeenAt)
	document.Removed = removedEvidenceOf(removed)
	document.NextCommands = []string{}
	return document
}

// removedPodRecommendation is the recommendation for a removed Pod, from its
// last recorded state and judged when it was last seen. The steps are kept:
// they concern the workload's settings, which outlive the Pod.
func removedPodRecommendation(target explanationTarget, removed client.RemovedPod) recommendationDocument {
	document := podRecommendation(target, removed.Snapshot, removed.LastSeenAt.UTC())
	document.GeneratedAt = time.Now().UTC()
	document.Removed = removedEvidenceOf(removed)
	document.Finding.Caveats = append(document.Finding.Caveats,
		"No node reports this Pod any more. The steps come from its last recorded state; apply them to its workload or to the Pod that replaced it.")
	return document
}

func writeRemovedPodHeader(w io.Writer, removed client.RemovedPod) {
	fmt.Fprintln(w, "Removed Pod: no node reports this Pod any more.")
	fmt.Fprintf(w, "  last seen: %s (%s ago)\n", removed.LastSeenAt.UTC().Format(time.RFC3339), formatAgeAt(removed.LastSeenAt, time.Now().UTC()))
	fmt.Fprintf(w, "  removed:   %s\n", removed.RemovedAt.UTC().Format(time.RFC3339))
	fmt.Fprintln(w, "  What follows is its last recorded state, not a current reading.")
	fmt.Fprintln(w)
}

func writeRemovedPodExplanation(w io.Writer, output string, removed client.RemovedPod) error {
	if output != "text" {
		return writeExplanationDocument(w, output, removedPodExplanation(removed))
	}
	writeRemovedPodHeader(w, removed)
	printPodExplanationBody(w, removed.Snapshot, evidenceClock{at: removed.LastSeenAt.UTC(), relation: "before it was last seen"})
	return nil
}

// removedPodHistoryNotice explains an empty history for a Pod the collector
// still holds removed records of: its series has aged out, and explain pod
// can show its last recorded state. It returns nil for any other Pod.
func removedPodHistoryNotice(ctx context.Context, reader client.SnapshotReader, namespace, name string) error {
	if _, found := readRemovedPod(ctx, reader, namespace, name); !found {
		return nil
	}
	return fmt.Errorf("no history for Pod %s/%s: no node reports it any more and its history has aged out; run kubectl memlens explain pod %s -n %s for its last recorded state",
		namespace, name, name, namespace)
}

// removedPodHistoryLine closes the history of a Pod no node reports any more:
// when it was removed and how its last recorded state ended (ADR 0040). It is
// empty for a Pod that is still current.
func removedPodHistoryLine(ctx context.Context, reader client.SnapshotReader, namespace, name string) string {
	removed, found := readRemovedPod(ctx, reader, namespace, name)
	if !found {
		return ""
	}
	outcome := api.PodEndedOutcome(removed.Snapshot)
	resource := ""
	if disruption := removed.Snapshot.Context.Disruption; disruption.Validate() == nil {
		resource = disruption.EvictionResource
	}
	return fmt.Sprintf("Removed at %s; last recorded outcome: %s.\n", removed.RemovedAt.UTC().Format(time.RFC3339), removedOutcomeText(outcome, resource))
}
