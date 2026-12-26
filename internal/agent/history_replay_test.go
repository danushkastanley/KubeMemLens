package agent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// replayCollector is a collector as the publisher sees it: an epoch that the
// test can change, and an answer for each post chosen by the test.
type replayCollector struct {
	t      *testing.T
	epoch  string
	schema int
	answer func(post int, request api.NodeSnapshotRequest) int
	posts  []api.NodeSnapshotRequest
}

func (c *replayCollector) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		writePublisherJSON(c.t, w, schemaEpoch(c.schema, c.epoch))
		return
	}
	var request api.NodeSnapshotRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		c.t.Error(err)
	}
	c.posts = append(c.posts, request)
	status := http.StatusOK
	if request.Epoch != c.epoch {
		status = http.StatusConflict
	} else if c.answer != nil {
		status = c.answer(len(c.posts), request)
	}
	switch status {
	case http.StatusOK:
		writePublisherJSON(c.t, w, validPublisherResponse(false))
	case http.StatusConflict:
		w.WriteHeader(status)
		writePublisherJSON(c.t, w, metav1.Status{Reason: "epoch_mismatch", Code: int32(status)})
	default:
		w.WriteHeader(status)
		writePublisherJSON(c.t, w, metav1.Status{Reason: "invalid_snapshot", Code: int32(status)})
	}
}

// replayRun publishes scans of two Pods through a buffer: three under the
// first epoch, then, after the collector is replaced, as many as asked for.
func replayRun(t *testing.T, schema int, after int, answer func(post int, request api.NodeSnapshotRequest) int) (*replayCollector, []error) {
	t.Helper()
	collector := &replayCollector{t: t, epoch: "epoch-old", schema: schema}
	server := httptest.NewServer(collector)
	t.Cleanup(server.Close)
	publisher, err := newSnapshotPublisher(server.Client(), server.URL)
	if err != nil {
		t.Fatal(err)
	}
	publisher.retry = deterministicRetryPolicy(&[]time.Duration{})
	buffer := NewHistoryBuffer(HistoryBufferOptions{})
	publisher.ReplayHistoryFrom(buffer)
	at := time.Unix(1_800_000_000, 0).UTC()
	var errs []error
	for step := 0; step < 3+after; step++ {
		if step == 3 {
			collector.epoch, collector.posts, collector.answer = "epoch-new", nil, answer
		}
		at = at.Add(5 * time.Second)
		snapshot := bufferSnapshot(at, "a", "b")
		buffer.Record(snapshot)
		err := publisher.Publish(t.Context(), "node-uid-a", snapshot)
		if step >= 3 {
			errs = append(errs, err)
		}
	}
	return collector, errs
}

func pageSizes(posts []api.NodeSnapshotRequest) []int {
	sizes := make([]int, len(posts))
	for index, post := range posts {
		sizes[index] = -1
		if post.Replay != nil {
			sizes[index] = len(post.Replay.Series)
		}
	}
	return sizes
}

func TestPublisherReplaysOnlyWhatIsOlderThanItsFirstPostInTheNewEpoch(t *testing.T) {
	collector, errs := replayRun(t, api.HistoryReplaySnapshotSchemaVersion, 3, nil)
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	// Refused under the old epoch, sent again with no page, then one page.
	if sizes := pageSizes(collector.posts); !reflect.DeepEqual(sizes, []int{-1, -1, 2, -1}) {
		t.Fatalf("pages beside the posts were %v, want [-1 -1 2 -1]", sizes)
	}
	first := collector.posts[1].Snapshot.CapturedAt
	for _, series := range collector.posts[2].Replay.Series {
		if got := times(series.Points); len(got) != 3 || !series.Points[2].CapturedAt.Before(first) {
			t.Fatalf("Pod %s replayed points at %v; want the three scans before the first post the new epoch accepted, at %d", series.PodName, got, first.Unix())
		}
	}
}

func TestPublisherSendsNoPageToACollectorBelowSchemaTen(t *testing.T) {
	collector, errs := replayRun(t, api.NotRunningSnapshotSchemaVersion, 3, nil)
	if sizes := pageSizes(collector.posts); !reflect.DeepEqual(sizes, []int{-1, -1, -1, -1}) || errs[2] != nil {
		t.Fatalf("a schema 9 collector was sent pages %v (last error %v); it refuses a field it does not know", sizes, errs[2])
	}
}

func TestPublisherDoesNotRetryAPageTheCollectorRefused(t *testing.T) {
	collector, errs := replayRun(t, api.HistoryReplaySnapshotSchemaVersion, 4, func(post int, request api.NodeSnapshotRequest) int {
		if request.Replay != nil {
			return http.StatusBadRequest
		}
		return http.StatusOK
	})
	if sizes := pageSizes(collector.posts); !reflect.DeepEqual(sizes, []int{-1, -1, 2, -1, -1}) {
		t.Fatalf("pages beside the posts were %v, want the refused page sent once: [-1 -1 2 -1 -1]", sizes)
	}
	if errs[1] == nil || errs[2] != nil || errs[3] != nil {
		t.Fatalf("errors %v: want only the post that carried the page to fail", errs)
	}
}

func TestPublisherSendsAPageAgainWhenTheCollectorWasUnavailable(t *testing.T) {
	// Posts 3 to 6 are the four attempts of the scan that first carries the page.
	collector, errs := replayRun(t, api.HistoryReplaySnapshotSchemaVersion, 4, func(post int, request api.NodeSnapshotRequest) int {
		if post >= 3 && post <= 6 {
			return http.StatusServiceUnavailable
		}
		return http.StatusOK
	})
	if sizes := pageSizes(collector.posts); !reflect.DeepEqual(sizes, []int{-1, -1, 2, 2, 2, 2, 2, -1}) {
		t.Fatalf("pages beside the posts were %v, want the unanswered page sent again on the next scan and then no more", sizes)
	}
	if errs[1] == nil || errs[2] != nil || errs[3] != nil {
		t.Fatalf("errors %v: want only the scan whose four attempts were unavailable to fail", errs)
	}
}
