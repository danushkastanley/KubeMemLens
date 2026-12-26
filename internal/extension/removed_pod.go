package extension

import (
	"errors"
	"net/http"

	"github.com/danushkastanley/kube-memlens/internal/api"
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
