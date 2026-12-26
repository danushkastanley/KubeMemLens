package collector

import (
	"strings"
	"testing"

	"github.com/danushkastanley/kube-memlens/internal/api"
)

func TestValidatePodDisruption(t *testing.T) {
	evicted := api.PodDisruption{Evicted: true, EvictionResource: "memory", EvictionCause: api.EvictionCauseNodePressure, DisruptionReason: "TerminationByKubelet"}
	snapshot := func(schema int, onContainer, onNotRunning api.PodDisruption) api.AgentSnapshot {
		return api.AgentSnapshot{SchemaVersion: schema,
			Containers: []api.ContainerSnapshot{{ContainerName: "plain"}, {ContainerName: "app", Context: api.ContainerContext{PodDisruption: onContainer}}},
			NotRunning: []api.NotRunningContainer{{ContainerName: "sidecar", Context: api.ContainerContext{PodDisruption: onNotRunning}}}}
	}
	none := api.PodDisruption{}
	for name, test := range map[string]struct {
		snapshot api.AgentSnapshot
		refusal  string
	}{
		"nothing reported at schema 10":            {snapshot(api.HistoryReplaySnapshotSchemaVersion, none, none), ""},
		"evicted at schema 11":                     {snapshot(api.PodDisruptionSnapshotSchemaVersion, evicted, evicted), ""},
		"on a container at schema 10":              {snapshot(api.HistoryReplaySnapshotSchemaVersion, evicted, none), "containers[1].context.podDisruption requires snapshot schema 11"},
		"on a not-running container at schema 10":  {snapshot(api.HistoryReplaySnapshotSchemaVersion, none, evicted), "notRunning[0].context.podDisruption requires snapshot schema 11"},
		"a cause outside the vocabulary":           {snapshot(api.PodDisruptionSnapshotSchemaVersion, api.PodDisruption{Evicted: true, EvictionResource: "memory", EvictionCause: "leak"}, none), "containers[1].context.podDisruption: evictionCause"},
		"free text as the resource, not running":   {snapshot(api.PodDisruptionSnapshotSchemaVersion, none, api.PodDisruption{Evicted: true, EvictionResource: "The node was low", EvictionCause: api.EvictionCauseUnknown}), "notRunning[0].context.podDisruption: evictionResource"},
		"a classification without an eviction":     {snapshot(api.PodDisruptionSnapshotSchemaVersion, api.PodDisruption{EvictionCause: api.EvictionCauseUnknown}, none), "require evicted"},
		"a disruption reason that is not one word": {snapshot(api.PodDisruptionSnapshotSchemaVersion, api.PodDisruption{DisruptionReason: "by the kubelet"}, none), "disruptionReason"},
	} {
		err := validatePodDisruption(test.snapshot)
		switch {
		case test.refusal == "" && err != nil:
			t.Errorf("%s: refused: %v", name, err)
		case test.refusal != "" && (err == nil || !strings.Contains(err.Error(), test.refusal)):
			t.Errorf("%s: got %v, want a refusal containing %q", name, err, test.refusal)
		}
	}
}
