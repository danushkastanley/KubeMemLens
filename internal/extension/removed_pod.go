package extension

import (
	"errors"
	"net/http"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/collector"
	"github.com/danushkastanley/kube-memlens/internal/removedrecords"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	apirequest "k8s.io/apiserver/pkg/endpoints/request"
)

func removedRequested(value string) (bool, error) {
	switch value {
	case "":
		return false, nil
	case "true":
		return true, nil
	default:
		return false, errors.New("removed must be true when supplied")
	}
}

// serveRemovedPod answers a get of one Pod with removed=true: the last known
// state of a Pod that no node reports any more (ADR 0038). The request is
// authorised as the get of that Pod it is. A Pod that is still current is not
// a removed Pod, so the answer is 404 and the reader's ordinary get applies.
// A reader below schema 9 cannot be given not-running containers, which a
// removed Pod may consist of, so it is answered 404 as before.
func (h *ReadHandler) serveRemovedPod(w http.ResponseWriter, info *apirequest.RequestInfo, schema int) {
	now := h.now()
	if schema >= api.NotRunningSnapshotSchemaVersion && !h.podExists(info.Namespace, info.Name, now, schema) {
		if removed, found := h.store.RemovedPod(info.Namespace, info.Name, now); found {
			writeSnapshotReadJSON(w, schema, api.RemovedPodMemory{
				TypeMeta:   metav1.TypeMeta{APIVersion: readAPIVersion, Kind: "RemovedPodMemory"},
				ObjectMeta: metav1.ObjectMeta{Name: info.Name, Namespace: info.Namespace},
				RemovedAt:  removed.RemovedAt, LastSeenAt: removed.LastSeenAt, Snapshot: removed.Pod,
			}, h.opts.MaxResponseBytes)
			return
		}
	}
	writeReadError(w, http.StatusNotFound, metav1.StatusReasonNotFound, "requested resource was not found")
}

// removedSince reads the since parameter of a removed-Pod list: a duration
// back from now, at most the records' retention, which is also the default.
func removedSince(value string) (time.Duration, error) {
	if value == "" {
		return removedrecords.Retention, nil
	}
	since, err := time.ParseDuration(value)
	if err != nil || since <= 0 || since > removedrecords.Retention {
		return 0, errors.New("since must be a duration above 0 and at most " + removedrecords.Retention.String())
	}
	return since, nil
}

// serveRemovedPods answers a list of Pods with removed=true: the Pods in the
// scope that no node reports any more and whose last recorded state was an OOM
// kill or an eviction, newest removal first (ADR 0040). The request is
// authorised as the list of Pods it is. A reader below schema 11 cannot be
// told an eviction, so it is answered 404, as a collector from before this
// read answers a parameter it does not know with the ordinary list.
func (h *ReadHandler) serveRemovedPods(w http.ResponseWriter, scope collector.ReadScope, sinceParam string, schema int) {
	since, err := removedSince(sinceParam)
	if err != nil {
		writeReadError(w, http.StatusBadRequest, metav1.StatusReasonBadRequest, err.Error())
		return
	}
	if schema < api.PodDisruptionSnapshotSchemaVersion {
		writeReadError(w, http.StatusNotFound, metav1.StatusReasonNotFound, "requested resource was not found")
		return
	}
	now := h.now()
	pods, notListed := h.store.RemovedPods(scope, now, h.opts.SnapshotTTL, now.Add(-since), api.MaxRemovedPodsListed,
		func(pod api.PodSnapshot) bool { return api.PodEndedOutcome(pod) != "" })
	items := make([]api.RemovedPodMemory, len(pods))
	for index, removed := range pods {
		items[index] = api.RemovedPodMemory{
			ObjectMeta: metav1.ObjectMeta{Name: removed.Pod.PodName, Namespace: removed.Pod.Namespace},
			RemovedAt:  removed.RemovedAt, LastSeenAt: removed.LastSeenAt, Snapshot: removed.Pod,
		}
	}
	writeSnapshotReadJSON(w, schema, api.RemovedPodMemoryList{
		TypeMeta: metav1.TypeMeta{APIVersion: readAPIVersion, Kind: "RemovedPodMemoryList"}, Items: items, NotListed: notListed,
	}, h.opts.MaxResponseBytes)
}
