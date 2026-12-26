package cli

import (
	"context"
	"strings"
	"testing"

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
