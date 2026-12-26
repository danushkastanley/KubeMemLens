package collector

import (
	"net/http"
	"strings"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const removedPodsPath = "/api/v1/removed/pods/"

// writeRemovedPod serves the last recorded state of a Pod that no node
// reports any more (ADR 0038) on the collector's own API, for the direct and
// service-proxy connections. It answers 404 for a Pod that is current, so a
// running Pod is never read from a removed record, and for a reader older
// than schema 9, which cannot read the not-running containers in a record.
func writeRemovedPod(w http.ResponseWriter, r *http.Request, store *Store, opts HandlerOptions) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, removedPodsPath), "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" || len(parts[0]) > 253 || len(parts[1]) > 253 {
		writeError(w, http.StatusBadRequest, "removed path must be "+removedPodsPath+"{namespace}/{pod}")
		return
	}
	schema, err := readSnapshotSchema(w, r)
	if err != nil {
		return
	}
	namespace, name, now := parts[0], parts[1], time.Now().UTC()
	if schema >= api.NotRunningSnapshotSchemaVersion && !currentPod(store, namespace, name, now, opts.SnapshotTTL) {
		if removed, found := store.RemovedPod(namespace, name, now); found {
			writeBoundedJSON(w, api.SnapshotView(api.RemovedPodMemory{
				TypeMeta:   metav1.TypeMeta{APIVersion: api.MemoryAPIGroup + "/" + api.MemoryAPIVersion, Kind: "RemovedPodMemory"},
				ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
				RemovedAt:  removed.RemovedAt, LastSeenAt: removed.LastSeenAt, Snapshot: removed.Pod,
			}, schema), opts.MaxResponseBytes)
			return
		}
	}
	writeError(w, http.StatusNotFound, "no removed record is held for this Pod")
}

func currentPod(store *Store, namespace, name string, now time.Time, ttl time.Duration) bool {
	for _, pod := range store.ListPodsWithNotRunning(now, ttl) {
		if pod.Namespace == namespace && pod.PodName == name {
			return true
		}
	}
	return false
}
