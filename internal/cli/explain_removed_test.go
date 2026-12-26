package cli

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/client"
)

// removedOnly is a connection that can only answer for removed Pods.
type removedOnly struct {
	client.SnapshotReader
	held map[string]bool
}

func (r removedOnly) RemovedPod(_ context.Context, namespace, name string) (client.RemovedPod, error) {
	if r.held[namespace+"/"+name] {
		return client.RemovedPod{}, nil
	}
	return client.RemovedPod{}, &client.ReadError{Kind: client.ReadErrorNotFound, Operation: "get removed Pod"}
}

func TestHistoryForARemovedPodPointsAtExplainAndOnlyForThatPod(t *testing.T) {
	reader := removedOnly{held: map[string]bool{"shop/checkout": true}}
	notice := removedPodHistoryNotice(context.Background(), reader, "shop", "checkout")
	if notice == nil || !strings.Contains(notice.Error(), "kubectl memlens explain pod checkout -n shop") || !strings.Contains(notice.Error(), "aged out") {
		t.Fatalf("history of a removed Pod said %v; it must say the history has aged out and name explain pod for that Pod", notice)
	}
	for _, other := range [][2]string{{"shop", "basket"}, {"other", "checkout"}} {
		if notice := removedPodHistoryNotice(context.Background(), reader, other[0], other[1]); notice != nil {
			t.Fatalf("history of %s/%s, which has no removed record, got the removed notice: %v", other[0], other[1], notice)
		}
	}
	// A connection that cannot ask for removed Pods gets no notice.
	if notice := removedPodHistoryNotice(context.Background(), struct{ client.SnapshotReader }{}, "shop", "checkout"); notice != nil {
		t.Fatalf("a connection that cannot read removed Pods got the removed notice: %v", notice)
	}
}

// podsAndRemoved lists current Pods and holds removed ones, as the default
// connection does.
type podsAndRemoved struct {
	client.SnapshotReader
	current []api.PodSnapshot
	removed map[string]client.RemovedPod
}

func (r podsAndRemoved) Pods(context.Context) ([]api.PodSnapshot, error) { return r.current, nil }

func (r podsAndRemoved) RemovedPod(_ context.Context, namespace, name string) (client.RemovedPod, error) {
	if removed, ok := r.removed[namespace+"/"+name]; ok {
		return removed, nil
	}
	return client.RemovedPod{}, &client.ReadError{Kind: client.ReadErrorNotFound, Operation: "get removed Pod"}
}

func TestAPodIsReadAsRemovedOnlyWhenNoNodeReportsIt(t *testing.T) {
	lastSeen := time.Date(2027, 1, 15, 9, 0, 0, 0, time.UTC)
	gone := client.RemovedPod{RemovedAt: lastSeen.Add(time.Minute), LastSeenAt: lastSeen,
		Snapshot: api.PodSnapshot{Namespace: "shop", PodName: "checkout", NodeName: "node-old"}}
	reader := podsAndRemoved{
		current: []api.PodSnapshot{{Namespace: "shop", PodName: "basket"}, {Namespace: "shop", PodName: "reused", NodeName: "node-new"}},
		// "reused" also has a removed record, from an earlier Pod of that name.
		removed: map[string]client.RemovedPod{"shop/checkout": gone, "shop/reused": {Snapshot: api.PodSnapshot{Namespace: "shop", PodName: "reused", NodeName: "node-old"}}},
	}
	pod, removed, err := readPodOrRemoved(context.Background(), reader, "shop", "checkout")
	if err != nil || removed == nil || pod.NodeName != "node-old" || !removed.LastSeenAt.Equal(lastSeen) {
		t.Fatalf("shop/checkout, which no node reports, read as pod=%+v removed=%v err=%v; want its removed record", pod.NodeName, removed, err)
	}
	pod, removed, err = readPodOrRemoved(context.Background(), reader, "shop", "reused")
	if err != nil || removed != nil || pod.NodeName != "node-new" {
		t.Fatalf("shop/reused is running, but read as node=%q removed=%v err=%v; a current Pod must never be answered from a removed record", pod.NodeName, removed, err)
	}
	if _, removed, err := readPodOrRemoved(context.Background(), reader, "shop", "never-existed"); !client.IsNotFound(err) || removed != nil {
		t.Fatalf("a Pod that never existed read as removed=%v err=%v; want not found", removed, err)
	}
	if _, removed, err := readPodOrRemoved(context.Background(), reader, "other", "checkout"); !client.IsNotFound(err) || removed != nil {
		t.Fatalf("other/checkout read as removed=%v err=%v; a removed record must not answer for another namespace", removed, err)
	}
}

func TestARemovedPodsDocumentsSayItIsRemovedAndJudgeItWhenLastSeen(t *testing.T) {
	lastSeen := time.Now().UTC().Add(-50 * time.Minute)
	// OOM-killed two minutes before it was last seen: recent then, old now.
	pod := api.PodSnapshot{Namespace: "shop", PodName: "checkout"}
	pod.Context.RestartCount, pod.Context.LastTerminationKnown = 3, true
	pod.Context.LastTerminationReason, pod.Context.LastTerminationFinishedAt = "OOMKilled", lastSeen.Add(-2*time.Minute)
	removed := client.RemovedPod{RemovedAt: lastSeen.Add(time.Minute), LastSeenAt: lastSeen, Snapshot: pod}
	target := explanationTarget{Kind: "Pod", Namespace: "shop", Name: "checkout"}

	recommendation := removedPodRecommendation(target, removed)
	atLastSeen, now := podRecommendation(target, pod, lastSeen), podRecommendation(target, pod, time.Now().UTC())
	if recommendation.Finding.Diagnosis != atLastSeen.Finding.Diagnosis || recommendation.Finding.Severity != atLastSeen.Finding.Severity {
		t.Fatalf("the removed Pod was diagnosed %s/%s; judged when last seen it is %s/%s (and %s/%s judged now)", recommendation.Finding.Diagnosis,
			recommendation.Finding.Severity, atLastSeen.Finding.Diagnosis, atLastSeen.Finding.Severity, now.Finding.Diagnosis, now.Finding.Severity)
	}
	if recommendation.Removed == nil || !recommendation.Removed.LastSeenAt.Equal(lastSeen) || !recommendation.Removed.RemovedAt.Equal(removed.RemovedAt) {
		t.Fatalf("the recommendation's removed block is %+v; want the record's two times", recommendation.Removed)
	}
	if time.Since(recommendation.GeneratedAt) > time.Minute {
		t.Fatalf("generatedAt is %s, the time the Pod was last seen; it must be when the document was made", recommendation.GeneratedAt)
	}
	if caveats := strings.Join(recommendation.Finding.Caveats, " "); !strings.Contains(caveats, "No node reports this Pod any more") {
		t.Fatalf("the recommendation's caveats do not say the Pod is gone: %q", caveats)
	}
	if len(recommendation.Recommendations) != len(atLastSeen.Recommendations) {
		t.Fatalf("the removed Pod got %d steps, its last state gives %d", len(recommendation.Recommendations), len(atLastSeen.Recommendations))
	}

	explanation := removedPodExplanation(removed)
	if explanation.Removed == nil || explanation.NextCommands == nil || len(explanation.NextCommands) != 0 {
		t.Fatalf("the explanation has removed=%+v nextCommands=%v; want the removed block and an empty list of commands", explanation.Removed, explanation.NextCommands)
	}
}
