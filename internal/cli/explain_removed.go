package cli

import (
	"context"
	"fmt"
	"io"
	"time"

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

func writeRemovedPodExplanation(w io.Writer, output string, removed client.RemovedPod) error {
	// The Pod is judged at the moment it was last seen, so that an OOM kill
	// that was recent then is not aged by the time since.
	if output != "text" {
		document := podExplanationDocumentAt(removed.Snapshot, removed.LastSeenAt)
		document.Removed = &removedEvidence{RemovedAt: removed.RemovedAt.UTC(), LastSeenAt: removed.LastSeenAt.UTC()}
		document.NextCommands = []string{}
		return writeExplanationDocument(w, output, document)
	}
	now := time.Now().UTC()
	fmt.Fprintln(w, "Removed Pod: no node reports this Pod any more.")
	fmt.Fprintf(w, "  last seen: %s (%s ago)\n", removed.LastSeenAt.UTC().Format(time.RFC3339), formatAgeAt(removed.LastSeenAt, now))
	fmt.Fprintf(w, "  removed:   %s\n", removed.RemovedAt.UTC().Format(time.RFC3339))
	fmt.Fprintln(w, "  What follows is its last recorded state, not a current reading.")
	fmt.Fprintln(w)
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
